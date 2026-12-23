-- Program and subject offerings (ADR 0010). Element IDs (DEPR....) refer
-- to the VET Information Standard 1.0.0.

-- +goose Up

-- One offering per program or subject: what STARS calls a program offering
-- or subject offering. The id is the Program offering UID (DEPR0024) or
-- Subject offering UID (DEPR0026): created with the record and never
-- changed. product_id is unique because the standard allows one offering
-- per program or subject per RTO (BRDG00030, BRDG00031), and an install
-- serves one RTO (ADR 0011). Intakes, if added, will be children of an
-- offering. A subject offering's parent program offerings are the
-- offerings of the programs that contain it (catalogue.program_subjects).
CREATE TABLE catalogue.offerings (
    id         uuid        PRIMARY KEY,
    product_id uuid        NOT NULL UNIQUE REFERENCES catalogue.training_products (id),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Products added before offerings existed get their default offering.
INSERT INTO catalogue.offerings (id, product_id)
SELECT uuidv7(), id FROM catalogue.training_products;

-- +goose Down
DROP TABLE catalogue.offerings;
