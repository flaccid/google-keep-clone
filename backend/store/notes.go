package store

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flaccid/google-keep-clone/backend/formatting"
	notes "github.com/flaccid/google-keep-clone/backend/gen/notes"
)

type NoteStore struct {
	pool            *pgxpool.Pool
	attachmentStore AttachmentStore
	admission       NoteWriteAdmission
}

type noteRow struct {
	ID             uuid.UUID
	Title          string
	BodyType       *string
	BodyText       string
	BodyFormatting []byte
	Color          string
	Pinned         bool
	Archived       bool
	Trashed        bool
	TrashTime      *time.Time
	OwnerEmail     string
	OwnerAvatarURL string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

type listItemRow struct {
	ID        uuid.UUID
	NoteID    uuid.UUID
	ParentID  *uuid.UUID
	Text      string
	Checked   bool
	SortOrder int
	CreatedAt time.Time
	UpdatedAt time.Time
}

type labelRow struct {
	ID          uuid.UUID
	DisplayName string
}

type permissionRow struct {
	ID     uuid.UUID
	NoteID uuid.UUID
	Email  string
	Role   string
}

func NewNoteStore(pool *pgxpool.Pool, attachmentStore AttachmentStore) *NoteStore {
	return &NoteStore{pool: pool, attachmentStore: attachmentStore}
}

func (s *NoteStore) Create(ctx context.Context, owner string, title string, bodyType *string, bodyText string, color string, pinned bool, archived bool, labels []string, listItems []*notes.ListItem) (*notes.Note, error) {
	return s.CreateFormatted(ctx, owner, title, bodyType, bodyText, nil, color, pinned, archived, labels, listItems)
}

// CreateFormatted is Create with rich text formatting of a text body.
func (s *NoteStore) CreateFormatted(ctx context.Context, owner string, title string, bodyType *string, bodyText string, bodyFormatting *notes.TextFormatting, color string, pinned bool, archived bool, labels []string, listItems []*notes.ListItem) (*notes.Note, error) {
	if err := validateConstraints(bodyType, bodyText, listItems); err != nil {
		return nil, err
	}
	stored, err := storedFormatting(bodyType, bodyText, bodyFormatting)
	if err != nil {
		return nil, err
	}
	if len(formatting.Attachments(bodyFormatting)) > 0 && stored != nil {
		return nil, fmt.Errorf("body formatting: embedded attachment is not on the note")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)

	id := uuid.New()
	now := time.Now().UTC()
	ownerEmail := EmailFromContext(ctx)
	ownerAvatarURL := AvatarURLFromContext(ctx)

	_, err = tx.Exec(ctx, `
		INSERT INTO notes (id, owner, title, body_type, body_text, body_formatting, color, pinned, archived, owner_email, owner_avatar_url, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`, id, owner, title, bodyType, bodyText, stored, color, pinned, archived, ownerEmail, ownerAvatarURL, now, now)
	if err != nil {
		return nil, fmt.Errorf("insert note: %w", err)
	}

	if err := s.insertListItems(ctx, tx, id, nil, listItems); err != nil {
		return nil, err
	}

	for _, labelName := range labels {
		if err := s.ensureLabelOnNote(ctx, tx, owner, id, labelName); err != nil {
			return nil, err
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	return s.GetByID(ctx, owner, id)
}

func (s *NoteStore) GetByID(ctx context.Context, owner string, id uuid.UUID) (*notes.Note, error) {
	row, err := s.queryNote(ctx, owner, id)
	if err != nil {
		return nil, err
	}

	return s.assembleNote(ctx, row)
}

func (s *NoteStore) GetByName(ctx context.Context, owner string, name string) (*notes.Note, error) {
	id, err := parseNoteName(name)
	if err != nil {
		return nil, err
	}
	return s.GetByID(ctx, owner, id)
}

type pageCursor struct {
	Pinned    bool   `json:"p"`
	UpdatedAt string `json:"u"`
}

func encodeCursor(pinned bool, updatedAt time.Time) string {
	c := pageCursor{Pinned: pinned, UpdatedAt: updatedAt.Format(time.RFC3339Nano)}
	data, _ := json.Marshal(c)
	return base64.URLEncoding.EncodeToString(data)
}

func decodeCursor(token string) (*pageCursor, error) {
	data, err := base64.URLEncoding.DecodeString(token)
	if err != nil {
		return nil, fmt.Errorf("decode cursor: %w", err)
	}
	var c pageCursor
	if err := json.Unmarshal(data, &c); err != nil {
		return nil, fmt.Errorf("parse cursor: %w", err)
	}
	return &c, nil
}

func (s *NoteStore) List(ctx context.Context, owner string, pageSize *int, pageToken *string, filter *string, search *string) (*notes.ListNotesResponse, error) {
	limit := 20
	if pageSize != nil && *pageSize > 0 {
		limit = *pageSize
	}

	var conditions []string
	var args []any

	argIdx := 0
	email := EmailFromContext(ctx)
	if email != "" {
		argIdx++
		ownerIdx := argIdx
		argIdx++
		emailIdx := argIdx
		conditions = append(conditions, fmt.Sprintf(
			"(owner = $%d OR EXISTS (SELECT 1 FROM permissions WHERE note_id = notes.id AND email = $%d))",
			ownerIdx, emailIdx,
		))
		args = append(args, owner, email)
	} else {
		argIdx++
		conditions = append(conditions, fmt.Sprintf("owner = $%d", argIdx))
		args = append(args, owner)
	}

	if pageToken != nil && *pageToken != "" {
		cursor, err := decodeCursor(*pageToken)
		if err != nil {
			return nil, fmt.Errorf("invalid page token: %w", err)
		}
		argIdx++
		pinnedIdx := argIdx
		argIdx++
		updatedAtIdx := argIdx
		conditions = append(conditions, fmt.Sprintf(
			"(pinned < $%d OR (pinned = $%d AND updated_at < $%d))",
			pinnedIdx, pinnedIdx, updatedAtIdx,
		))
		pinnedVal := false
		if cursor.Pinned {
			pinnedVal = true
		}
		args = append(args, pinnedVal, cursor.UpdatedAt)
	}

	if filter != nil && *filter != "" {
		fr, err := safeFilter(*filter, argIdx+1)
		if err != nil {
			return nil, fmt.Errorf("invalid filter: %w", err)
		}
		conditions = append(conditions, fr.Clause)
		args = append(args, fr.Args...)
		argIdx += len(fr.Args)
	} else {
		conditions = append(conditions, "trashed = false")
	}

	if search != nil && *search != "" {
		argIdx++
		conditions = append(conditions, fmt.Sprintf(`(title ILIKE $%d OR body_text ILIKE $%d OR EXISTS (SELECT 1 FROM list_items li WHERE li.note_id = notes.id AND li.text ILIKE $%d))`, argIdx, argIdx, argIdx))
		term := strings.ReplaceAll(*search, "%", `\%`)
		term = strings.ReplaceAll(term, "_", `\_`)
		args = append(args, "%"+term+"%")
	}

	argIdx++
	limitArg := argIdx

	whereClause := strings.Join(conditions, " AND ")

	query := fmt.Sprintf(`
		SELECT id, title, body_type, body_text, body_formatting, color, pinned, archived, trashed, trash_time, owner_email, owner_avatar_url, created_at, updated_at
		FROM notes WHERE %s
		ORDER BY pinned DESC, updated_at DESC
		LIMIT $%d
	`, whereClause, limitArg)

	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query notes: %w", err)
	}
	defer rows.Close()

	var noteRows []noteRow
	for rows.Next() {
		var nr noteRow
		if err := rows.Scan(&nr.ID, &nr.Title, &nr.BodyType, &nr.BodyText, &nr.BodyFormatting, &nr.Color, &nr.Pinned, &nr.Archived, &nr.Trashed, &nr.TrashTime, &nr.OwnerEmail, &nr.OwnerAvatarURL, &nr.CreatedAt, &nr.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan note: %w", err)
		}
		noteRows = append(noteRows, nr)
	}

	notes_ := make([]*notes.Note, 0, len(noteRows))
	for _, nr := range noteRows {
		n, err := s.assembleNote(ctx, nr)
		if err != nil {
			return nil, err
		}
		notes_ = append(notes_, n)
	}

	var nextToken *string
	if len(notes_) == limit {
		last := noteRows[len(noteRows)-1]
		t := encodeCursor(last.Pinned, last.UpdatedAt)
		nextToken = &t
	}

	return &notes.ListNotesResponse{
		Notes:         notes_,
		NextPageToken: nextToken,
	}, nil
}

func (s *NoteStore) Update(ctx context.Context, owner string, id uuid.UUID, title *string, bodyType *string, bodyText *string, color *string, pinned *bool, archived *bool, labels []string, listItems []*notes.ListItem) (*notes.Note, error) {
	return s.UpdateFormatted(ctx, owner, id, title, bodyType, bodyText, nil, color, pinned, archived, labels, listItems)
}

// UpdateFormatted is Update with rich text formatting of a text body. Empty
// formatting removes it. When a text body is written without formatting
// (nil), existing formatting is kept only if the text is unchanged, so a
// client that does not know formatting can still edit the title.
func (s *NoteStore) UpdateFormatted(ctx context.Context, owner string, id uuid.UUID, title *string, bodyType *string, bodyText *string, bodyFormatting *notes.TextFormatting, color *string, pinned *bool, archived *bool, labels []string, listItems []*notes.ListItem) (*notes.Note, error) {
	var stored []byte
	if bodyType != nil || bodyText != nil || listItems != nil {
		bodyTextVal := ""
		if bodyText != nil {
			bodyTextVal = *bodyText
		}
		if err := validateConstraints(bodyType, bodyTextVal, listItems); err != nil {
			return nil, err
		}
		var err error
		if stored, err = storedFormatting(bodyType, bodyTextVal, bodyFormatting); err != nil {
			return nil, err
		}
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer tx.Rollback(ctx)
	if s.admission != nil {
		if err := s.admission(ctx, tx, id); err != nil {
			return nil, err
		}
	}

	now := time.Now().UTC()

	email := EmailFromContext(ctx)
	if !noteHasWriteAccess(ctx, tx, owner, email, id) {
		return nil, fmt.Errorf("permission denied")
	}

	if title != nil {
		_, err = tx.Exec(ctx, `UPDATE notes SET title = $1, updated_at = $2 WHERE id = $3`, *title, now, id)
		if err != nil {
			return nil, fmt.Errorf("update title: %w", err)
		}
	}

	if stored != nil {
		if err := checkEmbeddedAttachments(ctx, tx, id, bodyFormatting); err != nil {
			return nil, err
		}
	}

	if bodyType != nil && bodyText != nil {
		_, err = tx.Exec(ctx, `UPDATE notes SET body_type = $1, body_text = $2, updated_at = $3,
			body_formatting = CASE WHEN $1 <> 'text' THEN NULL WHEN $6 THEN $5::jsonb
				WHEN body_type = 'text' AND body_text = $2 THEN body_formatting END
			WHERE id = $4`, *bodyType, *bodyText, now, id, stored, bodyFormatting != nil)
		if err != nil {
			return nil, fmt.Errorf("update body: %w", err)
		}
	}

	if color != nil {
		_, err = tx.Exec(ctx, `UPDATE notes SET color = $1, updated_at = $2 WHERE id = $3`, *color, now, id)
		if err != nil {
			return nil, fmt.Errorf("update color: %w", err)
		}
	}

	if pinned != nil {
		_, err = tx.Exec(ctx, `UPDATE notes SET pinned = $1, updated_at = $2 WHERE id = $3`, *pinned, now, id)
		if err != nil {
			return nil, fmt.Errorf("update pinned: %w", err)
		}
	}

	if archived != nil {
		_, err = tx.Exec(ctx, `UPDATE notes SET archived = $1, updated_at = $2 WHERE id = $3`, *archived, now, id)
		if err != nil {
			return nil, fmt.Errorf("update archived: %w", err)
		}
	}

	if listItems != nil {
		_, err = tx.Exec(ctx, `DELETE FROM list_items WHERE note_id = $1`, id)
		if err != nil {
			return nil, fmt.Errorf("delete list items: %w", err)
		}
		if err := s.insertListItems(ctx, tx, id, nil, listItems); err != nil {
			return nil, err
		}
	}

	if labels != nil {
		_, err = tx.Exec(ctx, `DELETE FROM note_labels WHERE note_id = $1`, id)
		if err != nil {
			return nil, fmt.Errorf("delete note labels: %w", err)
		}
		for _, labelName := range labels {
			if err := s.ensureLabelOnNote(ctx, tx, owner, id, labelName); err != nil {
				return nil, err
			}
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}

	return s.GetByID(ctx, owner, id)
}

func (s *NoteStore) SetPinned(ctx context.Context, owner string, id uuid.UUID, pinned bool) (*notes.Note, error) {
	db, commit, rollback, err := s.beginAdmittedWrite(ctx, id)
	if err != nil {
		return nil, err
	}
	defer rollback()
	email := EmailFromContext(ctx)
	if !noteHasWriteAccess(ctx, db, owner, email, id) {
		return nil, fmt.Errorf("permission denied")
	}
	_, err = db.Exec(ctx, `UPDATE notes SET pinned = $1, updated_at = $2 WHERE id = $3`, pinned, time.Now().UTC(), id)
	if err != nil {
		return nil, fmt.Errorf("set pinned: %w", err)
	}
	if err := commit(); err != nil {
		return nil, err
	}
	return s.GetByID(ctx, owner, id)
}

func (s *NoteStore) SetArchived(ctx context.Context, owner string, id uuid.UUID, archived bool) (*notes.Note, error) {
	db, commit, rollback, err := s.beginAdmittedWrite(ctx, id)
	if err != nil {
		return nil, err
	}
	defer rollback()
	email := EmailFromContext(ctx)
	if !noteHasWriteAccess(ctx, db, owner, email, id) {
		return nil, fmt.Errorf("permission denied")
	}
	_, err = db.Exec(ctx, `UPDATE notes SET archived = $1, updated_at = $2 WHERE id = $3`, archived, time.Now().UTC(), id)
	if err != nil {
		return nil, fmt.Errorf("set archived: %w", err)
	}
	if err := commit(); err != nil {
		return nil, err
	}
	return s.GetByID(ctx, owner, id)
}

func (s *NoteStore) SetTrashed(ctx context.Context, owner string, id uuid.UUID, trashed bool) (*notes.Note, error) {
	db, commit, rollback, err := s.beginAdmittedWrite(ctx, id)
	if err != nil {
		return nil, err
	}
	defer rollback()
	email := EmailFromContext(ctx)
	if !noteHasWriteAccess(ctx, db, owner, email, id) {
		return nil, fmt.Errorf("permission denied")
	}
	var trashTime *time.Time
	if trashed {
		t := time.Now().UTC()
		trashTime = &t
	}
	_, err = db.Exec(ctx, `UPDATE notes SET trashed = $1, trash_time = $2, updated_at = $3 WHERE id = $4`, trashed, trashTime, time.Now().UTC(), id)
	if err != nil {
		return nil, fmt.Errorf("set trashed: %w", err)
	}
	if err := commit(); err != nil {
		return nil, err
	}
	return s.GetByID(ctx, owner, id)
}

func (s *NoteStore) Delete(ctx context.Context, owner string, id uuid.UUID) error {
	db, commit, rollback, err := s.beginAdmittedWrite(ctx, id)
	if err != nil {
		return err
	}
	defer rollback()
	// Only the owner can permanently delete
	var exists bool
	err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notes WHERE id = $1 AND owner = $2)`, id, owner).Scan(&exists)
	if err != nil || !exists {
		return fmt.Errorf("permission denied")
	}
	if s.attachmentStore != nil {
		if err := s.attachmentStore.DeleteNote(ctx, id); err != nil {
			return fmt.Errorf("delete note attachments: %w", err)
		}
	}
	_, err = db.Exec(ctx, `DELETE FROM notes WHERE id = $1 AND owner = $2`, id, owner)
	if err != nil {
		return fmt.Errorf("delete note: %w", err)
	}
	return commit()
}

func (s *NoteStore) queryNote(ctx context.Context, owner string, id uuid.UUID) (noteRow, error) {
	var nr noteRow
	email := EmailFromContext(ctx)
	var query string
	var args []any
	if email != "" {
		query = `
			SELECT id, title, body_type, body_text, body_formatting, color, pinned, archived, trashed, trash_time, owner_email, owner_avatar_url, created_at, updated_at
			FROM notes WHERE id = $1 AND (owner = $2 OR EXISTS (SELECT 1 FROM permissions WHERE note_id = notes.id AND email = $3))
		`
		args = []any{id, owner, email}
	} else {
		query = `
			SELECT id, title, body_type, body_text, body_formatting, color, pinned, archived, trashed, trash_time, owner_email, owner_avatar_url, created_at, updated_at
			FROM notes WHERE id = $1 AND owner = $2
		`
		args = []any{id, owner}
	}
	err := s.pool.QueryRow(ctx, query, args...).Scan(&nr.ID, &nr.Title, &nr.BodyType, &nr.BodyText, &nr.BodyFormatting, &nr.Color, &nr.Pinned, &nr.Archived, &nr.Trashed, &nr.TrashTime, &nr.OwnerEmail, &nr.OwnerAvatarURL, &nr.CreatedAt, &nr.UpdatedAt)
	if err != nil {
		if err == pgx.ErrNoRows {
			return nr, fmt.Errorf("note not found")
		}
		return nr, fmt.Errorf("query note: %w", err)
	}
	return nr, nil
}

func (s *NoteStore) assembleNote(ctx context.Context, row noteRow) (*notes.Note, error) {
	name := fmt.Sprintf("notes/%s", row.ID.String())
	createTime := row.CreatedAt.Format(time.RFC3339)
	updateTime := row.UpdatedAt.Format(time.RFC3339)

	n := &notes.Note{
		Name:       &name,
		CreateTime: &createTime,
		UpdateTime: &updateTime,
		Title:      &row.Title,
		Trashed:    &row.Trashed,
		Pinned:     &row.Pinned,
		Archived:   &row.Archived,
		Color:      ptr(notes.ColorValue(row.Color)),
	}

	if row.TrashTime != nil {
		t := row.TrashTime.Format(time.RFC3339)
		n.TrashTime = &t
	}

	bodyType := ""
	if row.BodyType != nil {
		bodyType = *row.BodyType
	}

	switch bodyType {
	case "list":
		items, err := s.getListItems(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		n.Body = &notes.Section{
			List: &notes.ListContent{
				ListItems: items,
			},
		}
	default:
		bodyFormatting, err := formatting.Unmarshal(row.BodyFormatting)
		if err != nil {
			return nil, fmt.Errorf("decode body formatting: %w", err)
		}
		n.Body = &notes.Section{
			Text: &notes.TextContent{
				Text:       &row.BodyText,
				Formatting: bodyFormatting,
			},
		}
	}

	labels, err := s.getLabels(ctx, row.ID)
	if err != nil {
		return nil, err
	}
	n.Labels = labels

	if s.attachmentStore != nil {
		atts, err := s.attachmentStore.ListByNote(ctx, row.ID)
		if err != nil {
			return nil, err
		}
		n.Attachments = atts
	}

	perms, err := s.listPermissions(ctx, row.ID, row.OwnerEmail, row.OwnerAvatarURL)
	if err != nil {
		return nil, err
	}
	n.Permissions = perms

	return n, nil
}

func (s *NoteStore) listPermissions(ctx context.Context, noteID uuid.UUID, ownerEmail, ownerAvatarURL string) ([]*notes.Permission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, email, role FROM permissions WHERE note_id = $1
	`, noteID)
	if err != nil {
		return nil, fmt.Errorf("query permissions: %w", err)
	}
	defer rows.Close()

	var result []*notes.Permission

	ownerRole := notes.Role("OWNER")
	ownerPermName := fmt.Sprintf("notes/%s/permissions/owner", noteID.String())
	result = append(result, &notes.Permission{
		Name:  &ownerPermName,
		Email: &ownerEmail,
		Role:  &ownerRole,
	})

	for rows.Next() {
		var id uuid.UUID
		var email, role string
		if err := rows.Scan(&id, &email, &role); err != nil {
			return nil, fmt.Errorf("scan permission: %w", err)
		}
		name := fmt.Sprintf("notes/%s/permissions/%s", noteID.String(), id.String())
		r := notes.Role(role)
		result = append(result, &notes.Permission{
			Name:  &name,
			Email: &email,
			Role:  &r,
		})
	}
	return result, nil
}

func (s *NoteStore) getListItems(ctx context.Context, noteID uuid.UUID) ([]*notes.ListItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, text, checked, sort_order, parent_id
		FROM list_items WHERE note_id = $1
		ORDER BY sort_order
	`, noteID)
	if err != nil {
		return nil, fmt.Errorf("query list items: %w", err)
	}
	defer rows.Close()

	var allItems []listItemRow
	for rows.Next() {
		var li listItemRow
		if err := rows.Scan(&li.ID, &li.Text, &li.Checked, &li.SortOrder, &li.ParentID); err != nil {
			return nil, fmt.Errorf("scan list item: %w", err)
		}
		allItems = append(allItems, li)
	}

	itemMap := make(map[uuid.UUID]*notes.ListItem)
	var rootItems []*notes.ListItem

	for _, li := range allItems {
		text := li.Text
		checked := li.Checked
		item := &notes.ListItem{
			Text:    &notes.TextContent{Text: &text},
			Checked: &checked,
		}
		itemMap[li.ID] = item
	}

	for _, li := range allItems {
		item := itemMap[li.ID]
		if li.ParentID != nil {
			if parent, ok := itemMap[*li.ParentID]; ok {
				parent.ChildListItems = append(parent.ChildListItems, item)
			}
		} else {
			rootItems = append(rootItems, item)
		}
	}

	return rootItems, nil
}

func (s *NoteStore) getLabels(ctx context.Context, noteID uuid.UUID) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT l.display_name FROM labels l
		JOIN note_labels nl ON nl.label_id = l.id
		WHERE nl.note_id = $1
		ORDER BY l.display_name
	`, noteID)
	if err != nil {
		return nil, fmt.Errorf("query labels: %w", err)
	}
	defer rows.Close()

	var labels []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, fmt.Errorf("scan label: %w", err)
		}
		labels = append(labels, name)
	}
	return labels, nil
}

func (s *NoteStore) insertListItems(ctx context.Context, tx pgx.Tx, noteID uuid.UUID, parentID *uuid.UUID, items []*notes.ListItem) error {
	for i, item := range items {
		id := uuid.New()
		text := ""
		if item.Text != nil && item.Text.Text != nil {
			text = *item.Text.Text
		}
		checked := false
		if item.Checked != nil {
			checked = *item.Checked
		}

		_, err := tx.Exec(ctx, `
			INSERT INTO list_items (id, note_id, parent_id, text, checked, sort_order, created_at, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, id, noteID, parentID, text, checked, i, time.Now().UTC(), time.Now().UTC())
		if err != nil {
			return fmt.Errorf("insert list item: %w", err)
		}

		if len(item.ChildListItems) > 0 {
			if err := s.insertListItems(ctx, tx, noteID, &id, item.ChildListItems); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *NoteStore) ensureLabelOnNote(ctx context.Context, tx pgx.Tx, owner string, noteID uuid.UUID, labelName string) error {
	var labelID uuid.UUID
	err := tx.QueryRow(ctx,
		`INSERT INTO labels (id, owner, display_name) VALUES ($1, $2, $3) ON CONFLICT (owner, display_name) DO UPDATE SET display_name = EXCLUDED.display_name RETURNING id`,
		uuid.New(), owner, labelName).Scan(&labelID)
	if err != nil {
		return fmt.Errorf("upsert label: %w", err)
	}

	_, err = tx.Exec(ctx, `INSERT INTO note_labels (note_id, label_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`, noteID, labelID)
	if err != nil {
		return fmt.Errorf("insert note label: %w", err)
	}

	return nil
}

var allowedFilterColumns = map[string]string{
	"trashed":    "trashed",
	"archived":   "archived",
	"pinned":     "pinned",
	"createTime": "created_at",
	"updateTime": "updated_at",
	"trashTime":  "trash_time",
}

type filterResult struct {
	Clause string
	Args   []any
}

func safeFilter(raw string, startIdx int) (*filterResult, error) {
	parts := strings.Split(raw, " AND ")
	result := &filterResult{}
	var clauses []string
	idx := startIdx

	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}

		// Handle negation shorthand: -field  →  field = false
		if strings.HasPrefix(part, "-") {
			col := strings.TrimPrefix(part, "-")
			col = strings.TrimSpace(col)
			dbCol, ok := allowedFilterColumns[col]
			if !ok {
				return nil, fmt.Errorf("disallowed column: %q", col)
			}
			result.Args = append(result.Args, false)
			clauses = append(clauses, fmt.Sprintf("%s = $%d", dbCol, idx))
			idx++
			continue
		}

		// Parse operator
		var col, op, val string
		for _, possibleOp := range []string{" != ", " >= ", " <= ", " = ", " > ", " < "} {
			pairs := strings.SplitN(part, possibleOp, 2)
			if len(pairs) == 2 {
				col = strings.TrimSpace(pairs[0])
				op = strings.TrimSpace(possibleOp)
				val = strings.TrimSpace(pairs[1])
				break
			}
		}
		if col == "" {
			return nil, fmt.Errorf("malformed filter condition: %q", part)
		}

		dbCol, ok := allowedFilterColumns[col]
		if !ok {
			return nil, fmt.Errorf("disallowed column: %q", col)
		}

		// Strip surrounding quotes from timestamp values
		val = strings.Trim(val, `"`)

		switch col {
		case "trashed", "archived", "pinned":
			if val != "true" && val != "false" {
				return nil, fmt.Errorf("invalid boolean value for %s: %q", col, val)
			}
			result.Args = append(result.Args, val == "true")
		default:
			// timestamp columns: validate RFC3339 format
			if _, err := time.Parse(time.RFC3339, val); err != nil {
				return nil, fmt.Errorf("invalid timestamp value for %s: %q", col, val)
			}
			result.Args = append(result.Args, val)
		}

		clauses = append(clauses, fmt.Sprintf("%s %s $%d", dbCol, op, idx))
		idx++
	}

	result.Clause = strings.Join(clauses, " AND ")
	return result, nil
}

// validateConstraints checks that note data conforms to Google Keep API limits.
func validateConstraints(bodyType *string, bodyText string, listItems []*notes.ListItem) error {
	if bodyType != nil && *bodyType == "text" && len(bodyText) > 20000 {
		return fmt.Errorf("body text must be less than 20,000 characters")
	}
	if countListItems(listItems) > MaxListItems {
		return fmt.Errorf("a note can have at most %d checklist items, including nested items", MaxListItems)
	}
	for _, item := range listItems {
		if err := validateListItemText(item); err != nil {
			return err
		}
	}
	return nil
}

// MaxListItems bounds a note's whole checklist tree, nested items included.
const MaxListItems = 1000

func countListItems(items []*notes.ListItem) int {
	n := len(items)
	for _, item := range items {
		if item != nil {
			n += countListItems(item.ChildListItems)
		}
	}
	return n
}

func validateListItemText(item *notes.ListItem) error {
	if item.Text != nil && item.Text.Text != nil && len(*item.Text.Text) > 1000 {
		return fmt.Errorf("list item text must be less than 1,000 characters")
	}
	for _, child := range item.ChildListItems {
		if err := validateListItemText(child); err != nil {
			return err
		}
	}
	return nil
}

// hasWriteAccess reports whether the caller (identified by owner UUID and
// optionally email) is allowed to modify the given note: either the note owner
// or a collaborator with WRITER role.
func (s *NoteStore) hasWriteAccess(ctx context.Context, owner, email string, noteID uuid.UUID) bool {
	return noteHasWriteAccess(ctx, s.pool, owner, email, noteID)
}

func noteHasWriteAccess(ctx context.Context, db noteWriteDB, owner, email string, noteID uuid.UUID) bool {
	if email == "" {
		var exists bool
		err := db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM notes WHERE id = $1 AND owner = $2)`, noteID, owner).Scan(&exists)
		return err == nil && exists
	}
	var exists bool
	err := db.QueryRow(ctx, `
		SELECT EXISTS(
			SELECT 1 FROM notes WHERE id = $1 AND owner = $2
			UNION
			SELECT 1 FROM permissions WHERE note_id = $1 AND email = $3 AND role = 'WRITER'
		)
	`, noteID, owner, email).Scan(&exists)
	return err == nil && exists
}

func parseNoteName(name string) (uuid.UUID, error) {
	if len(name) > 6 && name[:6] == "notes/" {
		name = name[6:]
	}
	return uuid.Parse(name)
}

func ptr[T any](v T) *T {
	return &v
}

// checkEmbeddedAttachments reports an error unless every attachment f embeds
// belongs to the note.
func checkEmbeddedAttachments(ctx context.Context, db noteWriteDB, noteID uuid.UUID, f *notes.TextFormatting) error {
	ids := formatting.Attachments(f)
	if len(ids) == 0 {
		return nil
	}
	parsed := make([]uuid.UUID, len(ids))
	for i, id := range ids {
		var err error
		if parsed[i], err = uuid.Parse(id); err != nil {
			return fmt.Errorf("body formatting: embedded attachment is not on the note")
		}
	}
	var found int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM attachments WHERE note_id = $1 AND id = ANY($2)`, noteID, parsed).Scan(&found); err != nil {
		return fmt.Errorf("check embedded attachments: %w", err)
	}
	if found != len(ids) {
		return fmt.Errorf("body formatting: embedded attachment is not on the note")
	}
	return nil
}

// storedFormatting validates formatting of a text body and encodes it for the
// body_formatting column; other bodies carry none.
func storedFormatting(bodyType *string, bodyText string, f *notes.TextFormatting) ([]byte, error) {
	if f == nil || bodyType == nil || *bodyType != "text" {
		return nil, nil
	}
	if err := formatting.Validate(bodyText, f); err != nil {
		return nil, fmt.Errorf("body formatting: %w", err)
	}
	return formatting.Marshal(f)
}
