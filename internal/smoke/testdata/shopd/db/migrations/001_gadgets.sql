-- +goose Up
CREATE TABLE gadgets (
    id   bigserial PRIMARY KEY,
    name text NOT NULL
);

-- +goose Down
DROP TABLE gadgets;
