// Package catalogue owns the training products the RTO offers:
// qualifications, units of competency and skill sets, and which units make
// up each qualification and skill set (ADR 0009). Products are entered by
// staff; a training.gov.au lookup will plug in behind ProductSource.
//
// Other modules may use only the exported API of this package. Its
// subpackages are internal to the module and must not be imported from
// outside it; depguard enforces this.
package catalogue
