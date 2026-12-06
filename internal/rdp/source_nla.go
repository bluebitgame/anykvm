package rdp

import (
	"bytes"
	"crypto/rand"
	"crypto/rc4"
	"crypto/tls"
	"encoding/asn1"
	"errors"
	"fmt"
	"time"

	"anykvm/internal/tlsconfig"
)

var errSourceNTLMChallenge = errors.New("receive NTLM challenge")
var errSourcePublicKeyBinding = errors.New("receive public-key binding after NTLM authentication")

func sourceNTLM(negotiate, challenge []byte, user, domain, password string) ([]byte, *ntlmSecurity, error) {
	if len(challenge) < 48 || !bytes.Equal(challenge[:8], ntlmSignature) || le.Uint32(challenge[8:]) != 2 {
		return nil, nil, errProtocol
	}
	flags := le.Uint32(challenge[20:])
	if flags&ntlmRequired != ntlmRequired {
		return nil, nil, fmt.Errorf("RDP NLA requires NTLMv2 signing and sealing")
	}
	flags &= ntlmRequired | ntlmVersion | ntlmKeyExch | 0x00820004
	info, err := ntlmField(challenge, 40, 48)
	if err != nil {
		return nil, nil, err
	}
	var avs []byte
	timestamp := make([]byte, 8)
	le.PutUint64(timestamp, uint64(time.Now().UnixNano()/100)+116444736000000000)
	hasStamp, hasFlags, ended := false, false, false
	for p := info; len(p) >= 4; {
		id, n := le.Uint16(p), int(le.Uint16(p[2:]))
		p = p[4:]
		if n > len(p) {
			return nil, nil, errProtocol
		}
		if id == 0 {
			if n != 0 || len(p) != 0 {
				return nil, nil, errProtocol
			}
			ended = true
			break
		}
		v := p[:n]
		p = p[n:]
		if id == 7 {
			if n != 8 {
				return nil, nil, errProtocol
			}
			copy(timestamp, v)
			hasStamp = true
		}
		if id == 6 {
			if n != 4 {
				return nil, nil, errProtocol
			}
			v = u32(le.Uint32(v) | 2)
			hasFlags = true
		}
		avs = append(avs, join(u16(int(id)), u16(len(v)), v)...)
	}
	if !ended {
		return nil, nil, errProtocol
	}
	if !hasStamp {
		avs = append(avs, join(u16(7), u16(8), timestamp)...)
	}
	if !hasFlags {
		avs = append(avs, join(u16(6), u16(4), u32(2))...)
	}
	avs = append(avs, 0, 0, 0, 0)
	nonce := make([]byte, 8)
	if _, err = rand.Read(nonce); err != nil {
		return nil, nil, err
	}
	blob := join([]byte{1, 1, 0, 0, 0, 0, 0, 0}, timestamp, nonce, make([]byte, 4), avs, make([]byte, 4))
	key := ntlmResponseKey(user, domain, password)
	proof := hmacMD5(key, challenge[24:32], blob)
	key = hmacMD5(key, proof)
	var encrypted []byte
	if flags&ntlmKeyExch != 0 {
		exported := make([]byte, 16)
		if _, err = rand.Read(exported); err != nil {
			return nil, nil, err
		}
		cipher, _ := rc4.NewCipher(key)
		encrypted = make([]byte, 16)
		cipher.XORKeyStream(encrypted, exported)
		key = exported
	}
	micOff := 64
	if flags&ntlmVersion != 0 {
		micOff = 72
	}
	p := make([]byte, micOff+16)
	copy(p, ntlmSignature)
	le.PutUint32(p[8:], 3)
	le.PutUint32(p[60:], flags)
	if micOff == 72 {
		copy(p[64:], []byte{6, 1, 0, 0, 0, 0, 0, 15})
	}
	for i, v := range [][]byte{make([]byte, 24), join(proof, blob), utf16Bytes(domain), utf16Bytes(user), nil, encrypted} {
		putNTLMField(p, 12+i*8, len(p), len(v))
		p = append(p, v...)
	}
	copy(p[micOff:], hmacMD5(key, negotiate, challenge, p))
	security := newNTLMSecurity(key, flags&ntlmKeyExch != 0)
	security.in, security.out = security.out, security.in
	return p, security, nil
}
func (s *sourceSession) sendTS(req tsRequest) error {
	req.Version = credSSPVersion
	p, e := asn1.Marshal(req)
	if e != nil {
		return e
	}
	return s.write(p)
}

func sourceSPNEGOInitial(negotiate []byte) []byte {
	mechanisms, _ := asn1.Marshal([]asn1.ObjectIdentifier{ntlmOID})
	oid, _ := asn1.Marshal(spnegoOID)
	token, _ := asn1.Marshal(negotiate)
	fields := join(berValue([]byte{0xa0}, mechanisms), berValue([]byte{0xa2}, token))
	return berValue([]byte{0x60}, join(oid, berValue([]byte{0xa0}, berValue([]byte{0x30}, fields))))
}

func sourceSPNEGOAuthenticate(auth, mic []byte) []byte {
	token, _ := asn1.Marshal(auth)
	signature, _ := asn1.Marshal(mic)
	// negState and supportedMech belong to the acceptor's response, not this
	// initiator token. The MIC protects the exact mechanism list offered above.
	return berValue([]byte{0xa1}, berValue([]byte{0x30}, join(berValue([]byte{0xa2}, token), berValue([]byte{0xa3}, signature))))
}

func sourceSPNEGOComplete(token []byte) ([]byte, error) {
	var outer, sequence asn1.RawValue
	rest, err := asn1.Unmarshal(token, &outer)
	if err != nil || len(rest) != 0 || outer.Class != 2 || outer.Tag != 1 || !outer.IsCompound {
		return nil, errProtocol
	}
	rest, err = asn1.Unmarshal(outer.Bytes, &sequence)
	if err != nil || len(rest) != 0 || sequence.Class != 0 || sequence.Tag != 16 || !sequence.IsCompound {
		return nil, errProtocol
	}
	var mic []byte
	last := -1
	for fields := sequence.Bytes; len(fields) > 0; {
		var field asn1.RawValue
		fields, err = asn1.Unmarshal(fields, &field)
		if err != nil || field.Class != 2 || !field.IsCompound || field.Tag <= last {
			return nil, errProtocol
		}
		last = field.Tag
		switch field.Tag {
		case 0:
			var state asn1.Enumerated
			rest, err = asn1.Unmarshal(field.Bytes, &state)
			if err != nil || len(rest) != 0 || state != 0 {
				return nil, errNLAAuth
			}
		case 1:
			var mechanism asn1.ObjectIdentifier
			rest, err = asn1.Unmarshal(field.Bytes, &mechanism)
			if err != nil || len(rest) != 0 || !mechanism.Equal(ntlmOID) {
				return nil, errNLAAuth
			}
		case 2:
			var response []byte
			rest, err = asn1.Unmarshal(field.Bytes, &response)
			if err != nil || len(rest) != 0 || len(response) != 0 {
				return nil, errProtocol
			}
		case 3:
			rest, err = asn1.Unmarshal(field.Bytes, &mic)
			if err != nil || len(rest) != 0 || len(mic) != 16 {
				return nil, errProtocol
			}
		default:
			return nil, errProtocol
		}
	}
	return mic, nil
}

func (s *sourceSession) sourceNLA(conn *tls.Conn, password string) error {
	negotiate := make([]byte, 40)
	copy(negotiate, ntlmSignature)
	le.PutUint32(negotiate[8:], 1)
	le.PutUint32(negotiate[12:], ntlmRequired|ntlmVersion|ntlmKeyExch|0x00800000)
	copy(negotiate[32:], []byte{6, 1, 0, 0, 0, 0, 0, 15})
	if err := s.sendTS(tsRequest{NegoTokens: []negoToken{{Token: sourceSPNEGOInitial(negotiate)}}}); err != nil {
		return err
	}
	req, err := readTSRequest(conn)
	if err != nil {
		return fmt.Errorf("%w: %w", errSourceNTLMChallenge, err)
	}
	if req.ErrorCode != 0 {
		return fmt.Errorf("NTLM challenge status 0x%08x: %w", req.ErrorCode, errNLAAuth)
	}
	if req.Version < 5 || len(req.NegoTokens) != 1 {
		return errNLAAuth
	}
	challenge, wrapped, err := unwrapNTLM(req.NegoTokens[0].Token)
	if err != nil {
		return err
	}
	auth, security, err := sourceNTLM(negotiate, challenge, s.opts.Username, s.opts.Domain, password)
	if err != nil {
		return err
	}
	certs := conn.ConnectionState().PeerCertificates
	if len(certs) == 0 {
		return errNLAAuth
	}
	pub, err := credSSPPublicKey(&tls.Certificate{Certificate: [][]byte{certs[0].Raw}})
	if err != nil {
		return err
	}
	nonce := make([]byte, 32)
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	if wrapped {
		mechanisms, _ := asn1.Marshal([]asn1.ObjectIdentifier{ntlmOID})
		auth = sourceSPNEGOAuthenticate(auth, security.mechMIC(mechanisms))
	}
	if err = s.sendTS(tsRequest{NegoTokens: []negoToken{{Token: auth}}, ClientNonce: nonce, PubKeyAuth: security.seal(credSSPBinding(pub, nonce, "Client-To-Server"))}); err != nil {
		return err
	}
	// Some Windows CredSSP peers establish TLS 1.3 but never return the binding.
	// Bound this compatibility probe only when policy permits a TLS 1.2 retry.
	if conn.ConnectionState().Version == tls.VersionTLS13 && tlsconfig.MinVersion() <= tls.VersionTLS12 && s.timeout > 0 {
		deadline := time.Now().Add(min(s.timeout, 3*time.Second))
		if !s.handshakeDeadline.IsZero() && s.handshakeDeadline.Before(deadline) {
			deadline = s.handshakeDeadline
		}
		_ = conn.SetReadDeadline(deadline)
	}
	req, err = readTSRequest(conn)
	_ = conn.SetReadDeadline(s.handshakeDeadline)
	if err != nil {
		return fmt.Errorf("%w: %w", errSourcePublicKeyBinding, err)
	}
	if req.ErrorCode != 0 {
		return fmt.Errorf("NTLM authentication status 0x%08x: %w", req.ErrorCode, errNLAAuth)
	}
	if req.Version < 5 || len(req.PubKeyAuth) == 0 {
		return errNLAAuth
	}
	if len(req.NegoTokens) > 1 || (!wrapped && len(req.NegoTokens) != 0) {
		return errProtocol
	}
	if len(req.NegoTokens) == 1 {
		mic, err := sourceSPNEGOComplete(req.NegoTokens[0].Token)
		if err != nil {
			return fmt.Errorf("SPNEGO completion: %w", err)
		}
		if len(mic) != 0 {
			mechanisms, _ := asn1.Marshal([]asn1.ObjectIdentifier{ntlmOID})
			if err := security.verifyMIC(mechanisms, mic); err != nil {
				return fmt.Errorf("SPNEGO server mechanism MIC: %w", err)
			}
		}
	}
	binding, err := security.unseal(req.PubKeyAuth)
	if err != nil || !bytes.Equal(binding, credSSPBinding(pub, nonce, "Server-To-Client")) {
		return fmt.Errorf("RDP NLA server public-key binding failed")
	}
	creds, err := asn1.Marshal(tsPasswordCredentials{Domain: utf16Bytes(s.opts.Domain), Username: utf16Bytes(s.opts.Username), Password: utf16Bytes(password)})
	if err != nil {
		return err
	}
	creds, err = asn1.Marshal(tsCredentials{Type: 1, Credentials: creds})
	if err != nil {
		return err
	}
	return s.sendTS(tsRequest{AuthInfo: security.seal(creds)})
}
