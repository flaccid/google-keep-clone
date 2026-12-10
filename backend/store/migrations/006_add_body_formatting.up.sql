-- Rich text formatting of a text note's body (an extension to the Keep API).
ALTER TABLE notes ADD COLUMN IF NOT EXISTS body_formatting jsonb;
