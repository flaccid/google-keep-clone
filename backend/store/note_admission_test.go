package store

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

type admissionAttachments struct {
	AttachmentStore
	calls int
	err   error
}

func (a *admissionAttachments) DeleteNote(context.Context, uuid.UUID) error { a.calls++; return a.err }

func TestNoteAdmissionSameTransactionAndCleanupOrder(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	_, err := pool.Exec(ctx, `CREATE TABLE admission_test_writes(note_id uuid,xid xid8);
	CREATE FUNCTION admission_test_guard() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
	IF NOT EXISTS(SELECT 1 FROM admission_test_writes WHERE note_id=OLD.id AND xid=pg_current_xact_id()) THEN
	RAISE EXCEPTION 'missing same transaction admission'; END IF;
	IF TG_OP='DELETE' THEN RETURN OLD; END IF; RETURN NEW; END $$;
	CREATE TRIGGER admission_test_guard BEFORE UPDATE OR DELETE ON notes FOR EACH ROW EXECUTE FUNCTION admission_test_guard()`)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, err := pool.Exec(ctx, `DROP TRIGGER admission_test_guard ON notes; DROP FUNCTION admission_test_guard(); DROP TABLE admission_test_writes`)
		require.NoError(t, err)
	})
	base := NewNoteStore(pool, nil)
	n, err := base.Create(ctx, testOwner, "admission", nil, "", "DEFAULT", false, false, nil, nil)
	require.NoError(t, err)
	id, err := parseNoteName(*n.Name)
	require.NoError(t, err)
	_, err = base.SetTrashed(ctx, testOwner, id, true)
	require.Error(t, err)
	t.Setenv("S3_ENDPOINT", "")
	t.Setenv("ATTACHMENT_STORE_DIR", t.TempDir())
	attachments := &admissionAttachments{AttachmentStore: NewAttachmentStore(pool)}
	deny := false
	s := NewNoteStoreWithAdmission(pool, attachments, func(ctx context.Context, tx pgx.Tx, note uuid.UUID) error {
		_, err := tx.Exec(ctx, `INSERT INTO admission_test_writes VALUES($1,pg_current_xact_id())`, note)
		if err != nil {
			return err
		}
		if deny {
			return errors.New("synthetic admission rejection")
		}
		return nil
	})
	_, err = s.SetPinned(ctx, testOwner, id, true)
	require.NoError(t, err)
	_, err = s.SetArchived(ctx, testOwner, id, true)
	require.NoError(t, err)
	_, err = s.SetTrashed(ctx, testOwner, id, true)
	require.NoError(t, err)
	title := "changed"
	_, err = s.Update(ctx, testOwner, id, &title, nil, nil, nil, nil, nil, nil, nil)
	require.NoError(t, err)
	updated, err := s.GetByID(ctx, testOwner, id)
	require.NoError(t, err)
	require.Equal(t, title, *updated.Title)
	require.True(t, *updated.Trashed)
	require.True(t, *updated.Pinned)
	require.True(t, *updated.Archived)
	deny = true
	require.Error(t, s.Delete(ctx, testOwner, id))
	require.Zero(t, attachments.calls)
	var count int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM admission_test_writes`).Scan(&count))
	require.Equal(t, 4, count)
	deny = false
	attachments.err = errors.New("synthetic cleanup failure")
	require.Error(t, s.Delete(ctx, testOwner, id))
	require.Equal(t, 1, attachments.calls)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM admission_test_writes`).Scan(&count))
	require.Equal(t, 4, count)
	attachments.err = nil
	require.NoError(t, s.Delete(ctx, testOwner, id))
	require.Equal(t, 2, attachments.calls)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM notes WHERE id=$1`, id).Scan(&count))
	require.Zero(t, count)
}
