-- +goose Up
-- Work notebooks ("cuadernos"): a tree of spaces of any depth. Suggested
-- nesting between types lives in code (space.SuggestedParents); the database
-- only enforces the tree shape that does not depend on the type.
CREATE TYPE space_type AS ENUM (
    'personal', 'company', 'client', 'department', 'team', 'portfolio', 'product',
    'project', 'service', 'library', 'documentation', 'research', 'operations',
    'sandbox', 'other'
);
CREATE TYPE space_status AS ENUM ('active', 'paused', 'archived');
CREATE TYPE repository_role AS ENUM ('source', 'docs', 'specs', 'infra', 'design', 'other');

CREATE TABLE space (
    id          uuid PRIMARY KEY,
    parent_id   uuid REFERENCES space (id) ON DELETE RESTRICT,
    type        space_type NOT NULL,
    name        text NOT NULL CHECK (btrim(name) <> ''),
    slug        text NOT NULL CHECK (slug <> ''),
    description text,
    status      space_status NOT NULL DEFAULT 'active',
    color       text,
    icon        text,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    CHECK (parent_id IS DISTINCT FROM id)
);
CREATE INDEX space_parent ON space (parent_id);
-- Siblings have distinct names (case-insensitive) and slugs; roots are
-- siblings of each other.
CREATE UNIQUE INDEX space_sibling_name ON space (parent_id, lower(name)) NULLS NOT DISTINCT;
CREATE UNIQUE INDEX space_sibling_slug ON space (parent_id, slug) NULLS NOT DISTINCT;

CREATE TABLE space_repository (
    id             uuid PRIMARY KEY,
    space_id       uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    role           repository_role NOT NULL,
    url            text NOT NULL,
    default_branch text NOT NULL DEFAULT 'main',
    is_primary     boolean NOT NULL DEFAULT false,
    label          text
);
CREATE INDEX space_repository_space ON space_repository (space_id, role);
CREATE UNIQUE INDEX space_repository_primary ON space_repository (space_id, role) WHERE is_primary;

CREATE TABLE tag (
    id         uuid PRIMARY KEY,
    name       text NOT NULL CHECK (btrim(name) <> ''),
    color      text,
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX tag_name ON tag (lower(name));

CREATE TABLE space_tag (
    space_id uuid NOT NULL REFERENCES space (id) ON DELETE CASCADE,
    tag_id   uuid NOT NULL REFERENCES tag (id) ON DELETE CASCADE,
    PRIMARY KEY (space_id, tag_id)
);
CREATE INDEX space_tag_tag ON space_tag (tag_id);

-- The root notebook every installation starts with (fixed id, see
-- space.PersonalID).
INSERT INTO space (id, type, name, slug)
VALUES ('01900000-0000-7000-8000-000000000001', 'personal', 'Personal', 'personal');

-- Existing work moves to Personal › Inbox; the Inbox exists only if there
-- was work to move.
INSERT INTO space (id, parent_id, type, name, slug)
SELECT '01900000-0000-7000-8000-000000000002', '01900000-0000-7000-8000-000000000001', 'sandbox', 'Inbox', 'inbox'
WHERE EXISTS (SELECT 1 FROM ideas);

ALTER TABLE ideas ADD COLUMN space_id uuid REFERENCES space (id) ON DELETE RESTRICT;
UPDATE ideas SET space_id = '01900000-0000-7000-8000-000000000002';
ALTER TABLE ideas ALTER COLUMN space_id SET NOT NULL;
CREATE INDEX ideas_space ON ideas (space_id);

-- +goose Down
DROP INDEX ideas_space;
ALTER TABLE ideas DROP COLUMN space_id;
DROP TABLE space_tag;
DROP TABLE tag;
DROP TABLE space_repository;
DROP TABLE space;
DROP TYPE repository_role;
DROP TYPE space_status;
DROP TYPE space_type;
