-- Student records: identity and contact details, as defined by the VET
-- Information Standard 1.0.0 (ADR 0012). Element IDs (DESH...., DELN....)
-- and rule IDs (BRD.....) refer to that standard. Synthetic data only
-- outside a real install.

-- +goose Up

-- Student identifiers assigned when staff do not enter one: 100001 upwards.
CREATE SEQUENCE students.student_identifier_seq START WITH 100001;

-- One row per student. The id is the Student UID (DESH0045): created with
-- the record and never changed. Students are never deleted.
CREATE TABLE students.students (
    id                    uuid        PRIMARY KEY,
    -- Student identifier (DESH0030_02): up to 10 printable characters with
    -- no leading or trailing space, unique ignoring case (BRDE00026).
    student_identifier    text        NOT NULL CHECK (student_identifier ~ '^[!-~]([ -~]{0,8}[!-~])?$'),
    -- Person title (DESH0021), first given name (DESH0010), other given
    -- name (DESH0019) and family name (DESH0009).
    person_title          text        CHECK (char_length(person_title) BETWEEN 1 AND 4),
    first_given_name      text        CHECK (char_length(first_given_name) BETWEEN 1 AND 40),
    other_given_name      text        CHECK (char_length(other_given_name) BETWEEN 1 AND 40),
    family_name           text        CHECK (char_length(family_name) BETWEEN 1 AND 40),
    -- Date of birth (DESH0002) and its accuracy code (DESH0044), which is
    -- required with a date (BRDG00006).
    date_of_birth         date,
    date_of_birth_accuracy text       CHECK (date_of_birth_accuracy IN ('year_month_day', 'year_month_only', 'year_only')),
    -- Gender (DESH0011).
    gender                text        CHECK (gender IN ('different_term', 'female', 'male', 'non_binary', 'prefer_not_to_answer')),
    -- Unique student identifier (DESH0030_06): 10 letters and digits, kept
    -- in upper case. usi_exempt is an individual exemption, reported as
    -- INDIV with the USI exemption indicator (DESH0043) set.
    usi                   text        CHECK (usi ~ '^[A-Z0-9]{10}$'),
    usi_exempt            boolean     NOT NULL DEFAULT false,
    -- Email address primary (DELN0009) and secondary (DELN0033): at most 80
    -- characters (BRDG00332, BRDG00333).
    email_primary         text        CHECK (char_length(email_primary) BETWEEN 3 AND 80),
    email_secondary       text        CHECK (char_length(email_secondary) BETWEEN 3 AND 80),
    -- Home, mobile and work telephone numbers (DELN0031_01, _02, _03): at
    -- most 20 characters, as entered.
    home_phone            text        CHECK (char_length(home_phone) BETWEEN 1 AND 20),
    mobile_phone          text        CHECK (char_length(mobile_phone) BETWEEN 1 AND 20),
    work_phone            text        CHECK (char_length(work_phone) BETWEEN 1 AND 20),
    created_at            timestamptz NOT NULL DEFAULT now(),
    updated_at            timestamptz NOT NULL DEFAULT now(),
    -- A first given name or family name (BRDE00010), and a first given name
    -- when there is an other given name (BRDG00226).
    CHECK (first_given_name IS NOT NULL OR family_name IS NOT NULL),
    CHECK (other_given_name IS NULL OR first_given_name IS NOT NULL),
    CHECK ((date_of_birth IS NULL) = (date_of_birth_accuracy IS NULL)),
    CHECK (NOT (usi_exempt AND usi IS NOT NULL)),
    -- The student identifier is not the USI (BRDG00114).
    CHECK (usi IS NULL OR upper(student_identifier) <> usi)
);

CREATE UNIQUE INDEX students_student_identifier_key ON students.students (upper(student_identifier));
-- One student per USI in the RTO (BRDG00198).
CREATE UNIQUE INDEX students_usi_key ON students.students (usi) WHERE usi IS NOT NULL;
CREATE INDEX students_name_idx ON students.students (lower(family_name), lower(first_given_name), id);

-- +goose Down
DROP TABLE students.students;
DROP SEQUENCE students.student_identifier_seq;
