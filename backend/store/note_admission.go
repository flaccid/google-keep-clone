package store

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// NoteWriteAdmission lets an embedding application coordinate existing-note
// writers in the very transaction that performs the write. It runs before
// authorization, row writes and external attachment cleanup. It must not commit
// or roll back tx. Returning an error prevents all those subsequent effects.
// The callback is responsible for any application-specific locking and binding
// revalidation. New-note creation does not call it (the identity is not reused).
type NoteWriteAdmission = func(context.Context, pgx.Tx, uuid.UUID) error

// WithWriteAdmission returns a configured copy, leaving the receiver unchanged.
// Configure the returned store before sharing it with request handlers.
func (s *NoteStore) WithWriteAdmission(admission NoteWriteAdmission) *NoteStore {
	copy := *s
	copy.admission = admission
	return &copy
}

// NewNoteStoreWithAdmission is opt-in; NewNoteStore retains its existing behavior.
func NewNoteStoreWithAdmission(pool *pgxpool.Pool, attachments AttachmentStore, admission NoteWriteAdmission) *NoteStore {
	s := NewNoteStore(pool, attachments)
	s.admission = admission
	return s
}

type noteWriteDB interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
	QueryRow(context.Context, string, ...any) pgx.Row
}

func (s *NoteStore) beginAdmittedWrite(ctx context.Context, id uuid.UUID) (noteWriteDB, func() error, func(), error) {
	if s.admission == nil {
		return s.pool, func() error { return nil }, func() {}, nil
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	rollback := func() { _ = tx.Rollback(context.Background()) }
	if err := s.admission(ctx, tx, id); err != nil {
		rollback()
		return nil, nil, nil, err
	}
	return tx, func() error { return tx.Commit(ctx) }, rollback, nil
}
