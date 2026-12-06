"""Persistent, repository-local signing identity for macOS development builds."""

from contextlib import contextmanager
import os
from pathlib import Path
import re
import secrets
import shlex
import subprocess
import tempfile


def run(command, description, password=None):
    result = subprocess.run(command, capture_output=True, text=True)
    if result.returncode:
        detail = (result.stderr or result.stdout).strip()
        if password:
            detail = detail.replace(password, "[redacted]")
        raise RuntimeError(f"{description}: {detail}")
    return result.stdout.strip()


class SigningIdentity:
    def __init__(self, identity, keychain=None):
        self.identity = identity
        self.keychain = keychain

    def sign(self, path, identifier=None):
        command = ["codesign", "--force", "--sign", self.identity, "--timestamp=none"]
        if self.keychain:
            command += ["--keychain", str(self.keychain)]
            if identifier:
                # Pin the local certificate, never the changing executable hash.
                requirement = (f'designated => identifier "{identifier}" '
                               f'and certificate leaf = H"{self.identity}"')
                command += ["--identifier", identifier, "--requirements", "=" + requirement]
        command.append(str(path))
        run(command, f"Sign {path.name}")


def create_certificate(directory):
    key, certificate = directory / "private-key.pem", directory / "certificate.pem"
    if key.exists() and certificate.exists():
        return
    if (key.exists() or certificate.exists() or (directory / "identity.keychain-db").exists()
            or (directory / "keychain-password").exists()):
        raise RuntimeError(f"Incomplete signing identity in {directory}; restore its missing file "
                           "from backup instead of replacing the identity automatically")
    with tempfile.TemporaryDirectory(prefix=".certificate-", dir=directory) as temporary:
        temporary = Path(temporary)
        config = temporary / "openssl.cnf"
        config.write_text("""[req]
prompt = no
distinguished_name = subject
x509_extensions = signing
[subject]
CN = AnyKVM Local Development
[signing]
basicConstraints = critical,CA:FALSE
keyUsage = critical,digitalSignature
extendedKeyUsage = critical,codeSigning
subjectKeyIdentifier = hash
""")
        run(["openssl", "req", "-new", "-x509", "-newkey", "rsa:3072", "-nodes",
             "-days", "3650", "-config", str(config), "-keyout", str(temporary / key.name),
             "-out", str(temporary / certificate.name)], "Create local code-signing certificate")
        for destination in (key, certificate):
            source = temporary / destination.name
            source.chmod(0o600)
            source.replace(destination)


def create_keychain(directory, password):
    keychain = directory / "identity.keychain-db"
    if keychain.exists():
        return keychain
    run(["security", "create-keychain", "-p", password, str(keychain)],
        "Create local signing keychain", password)
    return keychain


def prepare_identity(directory):
    create_certificate(directory)
    fingerprint = run(["openssl", "x509", "-in", str(directory / "certificate.pem"),
                       "-noout", "-fingerprint", "-sha1"], "Read signing certificate fingerprint")
    fingerprint = fingerprint.rsplit("=", 1)[-1].replace(":", "").upper()
    if not re.fullmatch(r"[0-9A-F]{40}", fingerprint):
        raise RuntimeError("Invalid signing certificate fingerprint")
    password_path = directory / "keychain-password"
    if password_path.exists():
        password = password_path.read_text().strip()
        if not password:
            raise RuntimeError(f"Empty keychain password file: {password_path}")
    else:
        if (directory / "identity.keychain-db").exists():
            raise RuntimeError(f"Missing keychain password file: {password_path}; restore it from backup")
        password = secrets.token_hex(32)
        descriptor = os.open(password_path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600)
        with os.fdopen(descriptor, "w") as output:
            output.write(password + "\n")
    keychain = create_keychain(directory, password)
    keychain.chmod(0o600)
    run(["security", "unlock-keychain", "-p", password, str(keychain)], "Unlock signing keychain", password)
    identities = run(["security", "find-identity", "-p", "codesigning", str(keychain)], "Read signing identities")
    if fingerprint not in identities:
        with tempfile.TemporaryDirectory(prefix=".import-", dir=directory) as temporary:
            p12 = Path(temporary) / "identity.p12"
            # Pass the export password through a file, without putting it in argv.
            run(["openssl", "pkcs12", "-export", "-inkey", str(directory / "private-key.pem"),
                 "-in", str(directory / "certificate.pem"), "-out", str(p12),
                 "-keypbe", "PBE-SHA1-3DES", "-certpbe", "PBE-SHA1-3DES", "-macalg", "sha1",
                 "-passout", "file:" + str(password_path)], "Export signing identity")
            run(["security", "import", str(p12), "-k", str(keychain), "-P", password,
                 "-x", "-T", "/usr/bin/codesign"], "Import local signing identity", password)
        run(["security", "set-key-partition-list", "-S", "apple-tool:,apple:", "-s",
             "-k", password, str(keychain)], "Allow codesign to use the local signing key", password)
    return SigningIdentity(fingerprint, keychain)


@contextmanager
def signing_identity(root):
    explicit = os.environ.get("ANYKVM_CODESIGN_IDENTITY")
    if explicit:
        yield SigningIdentity(explicit)
        return
    # Imported only on the macOS signing path, so build.py still runs on Windows.
    import fcntl
    directory = Path(root).resolve() / "build" / "signing" / "macos"
    directory.mkdir(parents=True, mode=0o700, exist_ok=True)
    directory.chmod(0o700)
    with (directory / ".lock").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX)
        try:
            identity = prepare_identity(directory)
            search = shlex.split(run(["security", "list-keychains", "-d", "user"], "Read keychain search list"))
            if str(identity.keychain) not in search:
                run(["security", "list-keychains", "-d", "user", "-s", *search, str(identity.keychain)],
                    "Register local signing keychain")
            # Keep the keychain registered so macOS can resolve the public
            # signing certificate when validating the app after this build.
            # Locking below protects private-key operations between builds.
            yield identity
        finally:
            keychain = directory / "identity.keychain-db"
            if keychain.exists():
                run(["security", "lock-keychain", str(keychain)], "Lock local signing keychain")
