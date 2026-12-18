package store

import (
	"encoding/binary"
	"errors"

	bolt "go.etcd.io/bbolt"
)

// ErrQuotaExceeded is returned by QuotaReserve when the counter is full.
var ErrQuotaExceeded = errors.New("quota exceeded")

// quotaDayLen is the width of the "<YYYYMMDD>|" prefix of a quota key; the
// rest of the key names the subject (an account or an IP address).
const quotaDayLen = 8

func quotaCount(raw []byte) int {
	if len(raw) < 8 {
		return 0
	}
	return int(binary.BigEndian.Uint64(raw))
}

func quotaBytes(n int) []byte {
	var b [8]byte
	binary.BigEndian.PutUint64(b[:], uint64(n))
	return b[:]
}

// QuotaReserve takes one unit from key unless it already holds limit uses.
// Check and increment happen in a single write transaction, so concurrent
// callers cannot push the counter past the limit. It returns the new count.
func (s *Store) QuotaReserve(key string, limit int) (int, error) {
	used := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketQuota)
		n := quotaCount(b.Get([]byte(key)))
		if n >= limit {
			return ErrQuotaExceeded
		}
		n++
		if err := b.Put([]byte(key), quotaBytes(n)); err != nil {
			return err
		}
		used = n
		return nil
	})
	return used, err
}

// QuotaRelease gives one reserved unit back (the check it was for failed).
func (s *Store) QuotaRelease(key string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketQuota)
		n := quotaCount(b.Get([]byte(key)))
		if n == 0 {
			return nil
		}
		return b.Put([]byte(key), quotaBytes(n-1))
	})
}

// QuotaUsed reports how many units key holds.
func (s *Store) QuotaUsed(key string) int {
	used := 0
	_ = s.db.View(func(tx *bolt.Tx) error {
		used = quotaCount(tx.Bucket(bucketQuota).Get([]byte(key)))
		return nil
	})
	return used
}

// QuotaDeleteBefore removes every counter of days before day ("<YYYYMMDD>")
// and returns how many were removed.
func (s *Store) QuotaDeleteBefore(day string) (int, error) {
	n := 0
	err := s.db.Update(func(tx *bolt.Tx) error {
		var err error
		n, err = deleteWhere(tx, bucketQuota, func(k, _ []byte) bool {
			return len(k) > quotaDayLen && string(k[:quotaDayLen]) < day
		})
		return err
	})
	return n, err
}
