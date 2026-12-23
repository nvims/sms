-- Queries of the catalogue module. Run `go generate ./...` after editing.

-- name: InsertProduct :one
INSERT INTO catalogue.training_products (
    id, kind, reference_number, name, program_type, level_of_education,
    nominal_hours, field_of_education, occupation_identifier, vocational
) VALUES (
    sqlc.arg(id), sqlc.arg(kind), sqlc.arg(reference_number), sqlc.arg(name),
    sqlc.narg(program_type), sqlc.narg(level_of_education), sqlc.narg(nominal_hours),
    sqlc.narg(field_of_education), sqlc.narg(occupation_identifier), sqlc.narg(vocational)
)
RETURNING *;

-- name: GetProduct :one
SELECT * FROM catalogue.training_products WHERE id = sqlc.arg(id);

-- name: GetProductByReferenceNumber :one
SELECT * FROM catalogue.training_products
WHERE upper(reference_number) = upper(sqlc.arg(reference_number)::text);

-- name: GetProductForUpdate :one
SELECT * FROM catalogue.training_products WHERE id = sqlc.arg(id) FOR UPDATE;

-- name: ListProducts :many
-- pattern is an ILIKE pattern with \ as the escape character, or NULL.
SELECT * FROM catalogue.training_products
WHERE (sqlc.narg(kind)::text IS NULL OR kind = sqlc.narg(kind)::text)
  AND (sqlc.arg(include_inactive)::boolean OR active)
  AND (sqlc.narg(pattern)::text IS NULL
       OR reference_number ILIKE sqlc.narg(pattern)::text ESCAPE '\'
       OR name ILIKE sqlc.narg(pattern)::text ESCAPE '\')
ORDER BY upper(reference_number)
LIMIT sqlc.arg(max_rows);

-- name: UpdateProduct :one
UPDATE catalogue.training_products
SET name = sqlc.arg(name),
    program_type = sqlc.narg(program_type),
    level_of_education = sqlc.narg(level_of_education),
    nominal_hours = sqlc.narg(nominal_hours),
    field_of_education = sqlc.narg(field_of_education),
    occupation_identifier = sqlc.narg(occupation_identifier),
    vocational = sqlc.narg(vocational),
    active = sqlc.arg(active),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;

-- name: TouchProduct :exec
UPDATE catalogue.training_products SET updated_at = now() WHERE id = sqlc.arg(id);

-- name: UpsertProgramSubject :one
-- existed says whether the subject was already there, and previous_core
-- what its core flag was.
WITH previous AS (
    SELECT ps.core FROM catalogue.program_subjects ps
    WHERE ps.program_id = sqlc.arg(program_id) AND ps.subject_id = sqlc.arg(subject_id)
), upsert AS (
    INSERT INTO catalogue.program_subjects (program_id, subject_id, core)
    VALUES (sqlc.arg(program_id), sqlc.arg(subject_id), sqlc.arg(core))
    ON CONFLICT (program_id, subject_id) DO UPDATE SET core = EXCLUDED.core
)
SELECT EXISTS (SELECT 1 FROM previous) AS existed,
       coalesce((SELECT core FROM previous), false)::boolean AS previous_core;

-- name: DeleteProgramSubject :execrows
DELETE FROM catalogue.program_subjects
WHERE program_id = sqlc.arg(program_id) AND subject_id = sqlc.arg(subject_id);

-- name: ListProgramSubjects :many
SELECT sqlc.embed(p), ps.core
FROM catalogue.program_subjects ps
JOIN catalogue.training_products p ON p.id = ps.subject_id
WHERE ps.program_id = sqlc.arg(program_id)
ORDER BY ps.core DESC, upper(p.reference_number);

-- name: ListProgramsContaining :many
SELECT sqlc.embed(p), ps.core
FROM catalogue.program_subjects ps
JOIN catalogue.training_products p ON p.id = ps.program_id
WHERE ps.subject_id = sqlc.arg(subject_id)
ORDER BY upper(p.reference_number);

-- name: InsertOffering :exec
INSERT INTO catalogue.offerings (id, product_id) VALUES (sqlc.arg(id), sqlc.arg(product_id));

-- name: GetOffering :one
SELECT o.id, o.product_id, p.kind
FROM catalogue.offerings o
JOIN catalogue.training_products p ON p.id = o.product_id
WHERE o.id = sqlc.arg(id);

-- name: GetOfferingByProduct :one
SELECT o.id, o.product_id, p.kind
FROM catalogue.offerings o
JOIN catalogue.training_products p ON p.id = o.product_id
WHERE o.product_id = sqlc.arg(product_id);

-- name: ListParentOfferings :many
-- The offerings of the programs that contain a subject: its subject
-- offering's parent program offerings.
SELECT o.id
FROM catalogue.program_subjects ps
JOIN catalogue.offerings o ON o.product_id = ps.program_id
WHERE ps.subject_id = sqlc.arg(subject_id)
ORDER BY o.id;
