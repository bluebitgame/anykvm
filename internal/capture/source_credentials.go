package capture

import "sync/atomic"

// SourceCredentials is one immutable authentication snapshot for an upstream.
type SourceCredentials struct {
	Username, Password, PasswordEnv, Domain string
}

type SourceCredentialUpdater interface {
	UpdateSourceCredentials(SourceCredentials)
}

// SourceCredentialsStore publishes updates without waiting for network I/O.
// Clients snapshot it on Open and keep authenticated sessions unchanged.
type SourceCredentialsStore struct {
	latest atomic.Pointer[SourceCredentials]
}

func (s *SourceCredentialsStore) UpdateSourceCredentials(value SourceCredentials) {
	s.latest.Store(&value)
}

func (s *SourceCredentialsStore) SourceCredentials(fallback SourceCredentials) SourceCredentials {
	if value := s.latest.Load(); value != nil {
		return *value
	}
	return fallback
}
