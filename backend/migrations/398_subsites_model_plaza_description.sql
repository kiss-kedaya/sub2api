SET LOCAL lock_timeout = '5s';

ALTER TABLE subsites
    ADD COLUMN IF NOT EXISTS model_plaza_description TEXT NOT NULL DEFAULT '';
