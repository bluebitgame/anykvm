"""Independent CredSSP acceptor for the source client's wire regression test."""

import os
import socket
import ssl
import struct
import sys

import spnego


def receive_exact(conn, size):
    result = b""
    while len(result) < size:
        data = conn.recv(size - len(result))
        if not data:
            raise EOFError("client closed before authentication completed")
        result += data
    return result


def main():
    if sys.argv[2] == "1.3" and not ssl.HAS_TLSv1_3:
        print("TLS 1.3 unavailable", flush=True)
        return
    os.environ["NTLM_USER_FILE"] = sys.argv[1]
    context = spnego.server(protocol="credssp", credssp_min_protocol=5)
    tls_context = context.get_extra_info("sslcontext")
    version = ssl.TLSVersion.TLSv1_2 if sys.argv[2] == "1.2" else ssl.TLSVersion.TLSv1_3
    tls_context.minimum_version = tls_context.maximum_version = version
    with socket.socket() as listener:
        listener.bind(("127.0.0.1", 0))
        listener.listen(1)
        print("127.0.0.1:%d" % listener.getsockname()[1], flush=True)
        conn, _ = listener.accept()
        with conn:
            conn.settimeout(10)
            while not context.complete:
                header = receive_exact(conn, 5)
                record = header + receive_exact(conn, struct.unpack(">H", header[3:])[0])
                response = context.step(record)
                if response:
                    conn.sendall(response)
    credentials = context.get_extra_info("client_credential")
    assert credentials.domain_name == "ANYKVM"
    assert credentials.username == "anykvm"
    assert credentials.password == "test-password"
    print("credentials verified", flush=True)


if __name__ == "__main__":
    main()
