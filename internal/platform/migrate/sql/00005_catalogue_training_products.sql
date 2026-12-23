-- The catalogue: the programs and subjects the RTO offers, as defined by
-- the VET Information Standard 1.0.0, entered by staff (ADR 0009). Element
-- IDs (DEPR....) and rule IDs (BRD.....) refer to that standard.

-- +goose Up

-- One row per program (qualification, course or skill set) or subject (unit
-- of competency or module). The id is the Program UID (DEPR0023) or Subject
-- UID (DEPR0027): created with the record and never changed. Reference
-- number and kind never change either.
CREATE TABLE catalogue.training_products (
    id                   uuid        PRIMARY KEY,
    kind                 text        NOT NULL CHECK (kind IN ('program', 'subject')),
    -- Program or subject reference number (DEPR0011): up to 25 alphanumeric
    -- characters, kept as entered. Unique across programs and subjects,
    -- ignoring case (see the index below).
    reference_number     text        NOT NULL CHECK (reference_number ~ '^[A-Za-z0-9]{1,25}$'),
    -- Program or subject name (DEPR0009): up to 100 characters.
    name                 text        NOT NULL CHECK (char_length(name) BETWEEN 1 AND 100 AND name = btrim(name)),
    -- Program type (DEPR0015), programs only.
    program_type         text        CHECK (program_type IN (
                             'higher_qual_self_acc', 'jurisdictional_rec_prog', 'nat_accredited_qual',
                             'nat_course_self_man_acc', 'nat_rec_skill_set', 'other_program')),
    -- Program level of education (DEPR0003), programs only.
    level_of_education   text        CHECK (level_of_education IN (
                             'adv_dip', 'assoc_deg', 'bach_deg_honours', 'bach_deg_pass', 'bridging_enabling',
                             'cert_i', 'cert_ii', 'cert_iii', 'cert_iv', 'dip', 'edu_nec', 'grad_cert', 'grad_dip',
                             'other_non_award', 'stmt_of_attainment', 'vocational_degree', 'yr_10', 'yr_11', 'yr_12')),
    -- Nominal hours (DEPR0005): whole hours; at most 6000 for a program
    -- (BRDG00089) and 1500 for a subject (BRDG00025). Mandatory for a
    -- program (BRDG00026).
    nominal_hours        integer     CHECK (nominal_hours BETWEEN 0 AND 6000),
    -- Program (DEPR0004, 4 digits) or subject (DEPR0002, 6 digits) field of
    -- education code.
    field_of_education   text        CHECK (field_of_education ~ '^[0-9]{4}([0-9]{2})?$'),
    -- Occupation identifier (DEPR0001), programs only: an OSCA code, GEN19,
    -- GEN20 or NONVET.
    occupation_identifier text       CHECK (occupation_identifier ~ '^([1-8][0-9]{0,5}|GEN19|GEN20|NONVET)$'),
    -- Vocational education indicator (DEPR0022). NULL is not yet recorded.
    vocational           boolean,
    -- Inactive products are no longer offered but are kept, because
    -- enrolments and reports refer to them. Products are never deleted.
    active               boolean     NOT NULL DEFAULT true,
    created_at           timestamptz NOT NULL DEFAULT now(),
    updated_at           timestamptz NOT NULL DEFAULT now(),
    CHECK (kind = 'program' OR (program_type IS NULL AND level_of_education IS NULL AND occupation_identifier IS NULL)),
    CHECK (kind = 'program' OR nominal_hours IS NULL OR nominal_hours <= 1500),
    CHECK (kind = 'subject' OR nominal_hours IS NOT NULL),
    CHECK (field_of_education IS NULL OR char_length(field_of_education) = CASE kind WHEN 'program' THEN 4 ELSE 6 END)
);

CREATE UNIQUE INDEX training_products_reference_number_key ON catalogue.training_products (upper(reference_number));
CREATE INDEX training_products_kind_idx ON catalogue.training_products (kind, upper(reference_number));

-- The subjects that make up a program, from its training package or
-- curriculum. core is false for an elective. STARS does not take this: it
-- links subjects to programs through offerings. It is kept to guide
-- enrolment.
CREATE TABLE catalogue.program_subjects (
    program_id uuid        NOT NULL REFERENCES catalogue.training_products (id),
    subject_id uuid        NOT NULL REFERENCES catalogue.training_products (id),
    core       boolean     NOT NULL,
    added_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (program_id, subject_id),
    CHECK (program_id <> subject_id)
);

CREATE INDEX program_subjects_subject_idx ON catalogue.program_subjects (subject_id);

-- +goose Down
DROP TABLE catalogue.program_subjects;
DROP TABLE catalogue.training_products;
