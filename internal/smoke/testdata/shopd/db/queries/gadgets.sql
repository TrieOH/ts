-- name: GetGadget :one
SELECT * FROM gadgets
WHERE id = @id;
