-- Queries of the students module. Run `go generate ./...` after editing.

-- name: NextStudentIdentifier :one
SELECT nextval('students.student_identifier_seq')::bigint AS n;

-- name: StudentIdentifierTaken :one
SELECT EXISTS (
    SELECT 1 FROM students.students WHERE upper(student_identifier) = upper(sqlc.arg(student_identifier)::text)
) AS taken;

-- name: InsertStudent :one
INSERT INTO students.students (
    id, student_identifier, person_title, first_given_name, other_given_name, family_name,
    date_of_birth, date_of_birth_accuracy, gender, usi, usi_exempt,
    email_primary, email_secondary, home_phone, mobile_phone, work_phone
) VALUES (
    sqlc.arg(id), sqlc.arg(student_identifier), sqlc.narg(person_title), sqlc.narg(first_given_name),
    sqlc.narg(other_given_name), sqlc.narg(family_name), sqlc.narg(date_of_birth),
    sqlc.narg(date_of_birth_accuracy), sqlc.narg(gender), sqlc.narg(usi), sqlc.arg(usi_exempt),
    sqlc.narg(email_primary), sqlc.narg(email_secondary), sqlc.narg(home_phone),
    sqlc.narg(mobile_phone), sqlc.narg(work_phone)
)
RETURNING *;

-- name: GetStudent :one
SELECT * FROM students.students WHERE id = sqlc.arg(id);

-- name: GetStudentForUpdate :one
SELECT * FROM students.students WHERE id = sqlc.arg(id) FOR UPDATE;

-- name: ListStudents :many
-- pattern is an ILIKE pattern with \ as the escape character, or NULL. usi
-- matches a whole USI, in upper case.
SELECT * FROM students.students
WHERE sqlc.narg(pattern)::text IS NULL
   OR student_identifier ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR first_given_name ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR other_given_name ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR family_name ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR concat_ws(' ', first_given_name, other_given_name, family_name) ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR concat_ws(' ', first_given_name, family_name) ILIKE sqlc.narg(pattern)::text ESCAPE '\'
   OR usi = sqlc.narg(usi)::text
ORDER BY lower(family_name), lower(first_given_name), id
LIMIT sqlc.arg(max_rows);

-- name: ListPossibleDuplicates :many
-- Other students with the same names (case ignored), gender and date of
-- birth (BRDG00199).
SELECT id, student_identifier FROM students.students
WHERE id <> sqlc.arg(id)
  AND lower(coalesce(first_given_name, '')) = lower(sqlc.arg(first_given_name)::text)
  AND lower(coalesce(other_given_name, '')) = lower(sqlc.arg(other_given_name)::text)
  AND lower(coalesce(family_name, '')) = lower(sqlc.arg(family_name)::text)
  AND gender IS NOT DISTINCT FROM sqlc.narg(gender)::text
  AND date_of_birth = sqlc.arg(date_of_birth)
ORDER BY upper(student_identifier)
LIMIT 10;

-- name: UpdateStudent :one
UPDATE students.students
SET student_identifier = sqlc.arg(student_identifier),
    person_title = sqlc.narg(person_title),
    first_given_name = sqlc.narg(first_given_name),
    other_given_name = sqlc.narg(other_given_name),
    family_name = sqlc.narg(family_name),
    date_of_birth = sqlc.narg(date_of_birth),
    date_of_birth_accuracy = sqlc.narg(date_of_birth_accuracy),
    gender = sqlc.narg(gender),
    usi = sqlc.narg(usi),
    usi_exempt = sqlc.arg(usi_exempt),
    email_primary = sqlc.narg(email_primary),
    email_secondary = sqlc.narg(email_secondary),
    home_phone = sqlc.narg(home_phone),
    mobile_phone = sqlc.narg(mobile_phone),
    work_phone = sqlc.narg(work_phone),
    updated_at = now()
WHERE id = sqlc.arg(id)
RETURNING *;
