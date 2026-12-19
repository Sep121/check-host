package store

import (
	"encoding/json"
	"time"

	bolt "go.etcd.io/bbolt"
)

// User is an account created by a social login. Key is "<provider>:<subject>"
// and doubles as the bucket key, so one identity always maps to one user.
type User struct {
	Key       string    `json:"key"`
	Provider  string    `json:"provider"`
	Subject   string    `json:"subject"`
	Name      string    `json:"name"`
	Email     string    `json:"email,omitempty"`
	Username  string    `json:"username,omitempty"`
	Picture   string    `json:"picture,omitempty"`
	Plan      Plan      `json:"plan"`
	Banned    bool      `json:"banned"`
	CreatedAt time.Time `json:"created_at"`
	LastSeen  time.Time `json:"last_seen"`
}

// Session is one logged-in browser. The cookie carries the raw token; only
// its hash is persisted (as the bucket key), the same split node credentials
// use (hub.hashToken).
type Session struct {
	TokenHash string    `json:"token_hash"`
	UserKey   string    `json:"user_key"`
	IP        string    `json:"ip,omitempty"`
	UserAgent string    `json:"user_agent,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// OAuthState is one pending sign-in attempt. The browser has to present the
// same State again on the way back, and the PKCE Verifier never leaves the
// server.
type OAuthState struct {
	State     string    `json:"state"`
	Provider  string    `json:"provider"`
	Verifier  string    `json:"verifier"`
	Nonce     string    `json:"nonce,omitempty"`
	Redirect  string    `json:"redirect"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// ---- users ----

// PutUser stores a user (create or update).
func (s *Store) PutUser(u User) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		buf, err := json.Marshal(u)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketUsers).Put([]byte(u.Key), buf)
	})
}

// GetUser loads a user by key.
func (s *Store) GetUser(key string) (User, error) {
	var u User
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketUsers).Get([]byte(key))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &u)
	})
	return u, err
}

// AllUsers returns every stored user.
func (s *Store) AllUsers() ([]User, error) {
	var out []User
	err := s.db.View(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketUsers).ForEach(func(_, v []byte) error {
			var u User
			if err := json.Unmarshal(v, &u); err != nil {
				return err
			}
			out = append(out, u)
			return nil
		})
	})
	return out, err
}

// UpdateUser loads the user behind key, lets change edit it and stores the
// result, all in one transaction: a test taken or a month granted meanwhile
// is not overwritten by a stale copy. A user that does not exist yet starts
// as an empty record with that key, so change can tell by Provider or Key
// whether it is creating one. An error from change stores nothing.
func (s *Store) UpdateUser(key string, change func(*User) error) (User, error) {
	var u User
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketUsers)
		u = User{Key: key}
		if raw := b.Get([]byte(key)); raw != nil {
			if err := json.Unmarshal(raw, &u); err != nil {
				return err
			}
		}
		if err := change(&u); err != nil {
			return err
		}
		buf, err := json.Marshal(u)
		if err != nil {
			return err
		}
		return b.Put([]byte(key), buf)
	})
	return u, err
}

// ---- sessions ----

// PutSession stores a session (create or renew).
func (s *Store) PutSession(x Session) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		buf, err := json.Marshal(x)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketSessions).Put([]byte(x.TokenHash), buf)
	})
}

// GetSession loads a session by token hash.
func (s *Store) GetSession(tokenHash string) (Session, error) {
	var x Session
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketSessions).Get([]byte(tokenHash))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &x)
	})
	return x, err
}

// DeleteSession removes one session.
func (s *Store) DeleteSession(tokenHash string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket(bucketSessions).Delete([]byte(tokenHash))
	})
}

// DeleteUserSessions removes every session of one user (ban, plan change).
func (s *Store) DeleteUserSessions(userKey string) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		n, err = deleteWhere(tx, bucketSessions, func(_, v []byte) bool {
			var x Session
			return json.Unmarshal(v, &x) == nil && x.UserKey == userKey
		})
		return err
	})
	return n, err
}

// DeleteExpiredSessions removes sessions that ended before now.
func (s *Store) DeleteExpiredSessions(now time.Time) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		n, err = deleteWhere(tx, bucketSessions, func(_, v []byte) bool {
			var x Session
			return json.Unmarshal(v, &x) == nil && !x.ExpiresAt.After(now)
		})
		return err
	})
	return n, err
}

// ---- oauth states ----

// PutOAuthState stores a pending sign-in attempt.
func (s *Store) PutOAuthState(st OAuthState) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		buf, err := json.Marshal(st)
		if err != nil {
			return err
		}
		return tx.Bucket(bucketOAuth).Put([]byte(st.State), buf)
	})
}

// TakeOAuthState returns the pending attempt and deletes it in the same
// transaction, so a state can be redeemed exactly once. Expired or unknown
// states read as ErrNotFound.
func (s *Store) TakeOAuthState(state string, now time.Time) (OAuthState, error) {
	var st OAuthState
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketOAuth)
		raw := b.Get([]byte(state))
		if raw == nil {
			return ErrNotFound
		}
		if err := b.Delete([]byte(state)); err != nil {
			return err
		}
		if err := json.Unmarshal(raw, &st); err != nil {
			return err
		}
		if !st.ExpiresAt.After(now) {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return OAuthState{}, err
	}
	return st, nil
}

// DeleteExpiredOAuthStates removes sign-in attempts that expired before now.
func (s *Store) DeleteExpiredOAuthStates(now time.Time) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		n, err = deleteWhere(tx, bucketOAuth, func(_, v []byte) bool {
			var st OAuthState
			return json.Unmarshal(v, &st) == nil && !st.ExpiresAt.After(now)
		})
		return err
	})
	return n, err
}
