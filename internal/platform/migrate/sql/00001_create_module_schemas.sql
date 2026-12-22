-- Each module owns its own schema (see CLAUDE.md, "Architecture rules").
-- Modules never query another module's schema.

-- +goose Up
CREATE SCHEMA platform;
CREATE SCHEMA identity;
CREATE SCHEMA audit;
CREATE SCHEMA students;
CREATE SCHEMA catalogue;
CREATE SCHEMA enrolments;

-- +goose Down
-- RESTRICT: refuse to drop a schema that still holds objects.
DROP SCHEMA enrolments RESTRICT;
DROP SCHEMA catalogue RESTRICT;
DROP SCHEMA students RESTRICT;
DROP SCHEMA audit RESTRICT;
DROP SCHEMA identity RESTRICT;
DROP SCHEMA platform RESTRICT;
