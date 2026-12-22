-- Queries of the catalogue module. Run `go generate ./...` after editing.

-- name: InsertProduct :one
INSERT INTO catalogue.training_products (id, code, title, kind)
VALUES (sqlc.arg(id), sqlc.arg(code), sqlc.arg(title), sqlc.arg(kind))
RETURNING id, code, title, kind, active, created_at, updated_at;

-- name: GetProduct :one
SELECT id, code, title, kind, active, created_at, updated_at
FROM catalogue.training_products WHERE id = sqlc.arg(id);

-- name: GetProductByCode :one
SELECT id, code, title, kind, active, created_at, updated_at
FROM catalogue.training_products WHERE code = sqlc.arg(code);

-- name: GetProductForUpdate :one
SELECT id, code, title, kind, active, created_at, updated_at
FROM catalogue.training_products WHERE id = sqlc.arg(id) FOR UPDATE;

-- name: ListProducts :many
-- pattern is an ILIKE pattern with \ as the escape character, or NULL.
SELECT id, code, title, kind, active, created_at, updated_at
FROM catalogue.training_products
WHERE (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.arg(include_inactive)::boolean OR active)
  AND (sqlc.narg(pattern)::text IS NULL
       OR code ILIKE sqlc.narg(pattern)::text ESCAPE '\'
       OR title ILIKE sqlc.narg(pattern)::text ESCAPE '\')
ORDER BY code
LIMIT sqlc.arg(max_rows);

-- name: UpdateProduct :one
UPDATE catalogue.training_products
SET title = sqlc.arg(title), active = sqlc.arg(active), updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING id, code, title, kind, active, created_at, updated_at;

-- name: TouchProduct :exec
UPDATE catalogue.training_products SET updated_at = now() WHERE id = sqlc.arg(id);

-- name: UpsertProductUnit :one
-- existed says whether the unit was already there, and previous_core what
-- its core flag was.
WITH previous AS (
    SELECT pu.core FROM catalogue.product_units pu
    WHERE pu.product_id = sqlc.arg(product_id) AND pu.unit_id = sqlc.arg(unit_id)
), upsert AS (
    INSERT INTO catalogue.product_units (product_id, unit_id, core)
    VALUES (sqlc.arg(product_id), sqlc.arg(unit_id), sqlc.arg(core))
    ON CONFLICT (product_id, unit_id) DO UPDATE SET core = EXCLUDED.core
)
SELECT EXISTS (SELECT 1 FROM previous) AS existed,
       coalesce((SELECT core FROM previous), false)::boolean AS previous_core;

-- name: DeleteProductUnit :execrows
DELETE FROM catalogue.product_units
WHERE product_id = sqlc.arg(product_id) AND unit_id = sqlc.arg(unit_id);

-- name: ListProductUnits :many
SELECT p.id, p.code, p.title, p.kind, p.active, p.created_at, p.updated_at, pu.core
FROM catalogue.product_units pu
JOIN catalogue.training_products p ON p.id = pu.unit_id
WHERE pu.product_id = sqlc.arg(product_id)
ORDER BY pu.core DESC, p.code;

-- name: ListProductsContaining :many
SELECT p.id, p.code, p.title, p.kind, p.active, p.created_at, p.updated_at, pu.core
FROM catalogue.product_units pu
JOIN catalogue.training_products p ON p.id = pu.product_id
WHERE pu.unit_id = sqlc.arg(unit_id)
ORDER BY p.code;
