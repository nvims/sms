// Package catalogue owns the training products the RTO offers: programs
// (qualifications, courses and skill sets) and subjects (units and modules),
// as the VET Information Standard defines them, with its business rules, and
// which subjects make up each program (ADR 0009). Products are entered by
// staff; a training.gov.au lookup will plug in behind ProductSource.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package catalogue
