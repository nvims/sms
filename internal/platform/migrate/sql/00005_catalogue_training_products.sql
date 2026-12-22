-- The catalogue: training products the RTO offers, entered by staff
-- (ADR 0009). Qualifications and skill sets are made up of units.

-- +goose Up

-- One row per training product. The id is created with the record and never
-- changes, so STARS reporting can rely on it. Code and kind never change
-- either: a different code is a different product.
CREATE TABLE catalogue.training_products (
    id         uuid        PRIMARY KEY,
    code       text        NOT NULL UNIQUE CHECK (code ~ '^[A-Z0-9]{3,12}$'),
    title      text        NOT NULL CHECK (char_length(title) BETWEEN 1 AND 200),
    kind       text        NOT NULL CHECK (kind IN ('qualification', 'unit', 'skill_set')),
    -- Inactive products are no longer offered but are kept, because
    -- enrolments and reports refer to them. Products are never deleted.
    active     boolean     NOT NULL DEFAULT true,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE INDEX training_products_kind_code_idx ON catalogue.training_products (kind, code);

-- The units that make up a qualification or skill set. core is false for an
-- elective unit of a qualification; every unit of a skill set is core. The
-- module checks the kinds (product: qualification or skill set; unit: unit).
CREATE TABLE catalogue.product_units (
    product_id uuid        NOT NULL REFERENCES catalogue.training_products (id),
    unit_id    uuid        NOT NULL REFERENCES catalogue.training_products (id),
    core       boolean     NOT NULL,
    added_at   timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (product_id, unit_id),
    CHECK (product_id <> unit_id)
);

CREATE INDEX product_units_unit_idx ON catalogue.product_units (unit_id);

-- +goose Down
DROP TABLE catalogue.product_units;
DROP TABLE catalogue.training_products;
