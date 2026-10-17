-- +goose Up
-- What a person says about an integration operation: free comments, and the
-- reason they gave to integrate despite failed checks (kind override_reason).
-- They are never edited; the final merge report of the operation copies
-- them, and the API keeps listing them live after it.
CREATE TABLE integration_comments (
    id           bigserial PRIMARY KEY,
    operation_id text NOT NULL REFERENCES integration_operations (id),
    author       text NOT NULL DEFAULT '',
    body         text NOT NULL CHECK (body <> ''),
    kind         text NOT NULL DEFAULT 'comment' CHECK (kind IN ('comment', 'override_reason')),
    created_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX integration_comments_operation ON integration_comments (operation_id, id);

-- +goose Down
DROP TABLE integration_comments;
