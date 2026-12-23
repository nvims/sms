package catalogue

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The catalogue follows the VET Information Standard 1.0.0 (ADR 0009).
// Element IDs (DEPR....) and business rule IDs (BRD.....) below refer to it.

// Kind says whether a training product is a program or a subject.
type Kind string

// The kinds of training product.
const (
	// KindProgram is a qualification, course or skill set.
	KindProgram Kind = "program"
	// KindSubject is a unit of competency, accredited unit or module.
	KindSubject Kind = "subject"
)

// Kinds lists every kind, in display order.
func Kinds() []Kind { return []Kind{KindProgram, KindSubject} }

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return slices.Contains(Kinds(), k) }

// Label is k for display.
func (k Kind) Label() string {
	switch k {
	case KindProgram:
		return "Program"
	case KindSubject:
		return "Subject"
	default:
		return string(k)
	}
}

// Hint explains k to the person entering data.
func (k Kind) Hint() string {
	switch k {
	case KindProgram:
		return "A qualification, course or skill set."
	case KindSubject:
		return "A unit of competency, accredited unit or module."
	default:
		return ""
	}
}

// Option is one value of a code set, with its label from the standard.
type Option struct {
	Value string
	Label string
}

// ProgramTypes is the Program type code set (DEPR0015).
var ProgramTypes = []Option{
	{"nat_accredited_qual", "Nationally accredited qualification"},
	{"nat_rec_skill_set", "Nationally recognised skill set"},
	{"nat_course_self_man_acc", "Nationally recognised course - self-managed accreditation"},
	{"higher_qual_self_acc", "Higher-level qualification - self-accrediting authority"},
	{"jurisdictional_rec_prog", "Jurisdictionally recognised program"},
	{"other_program", "Other program"},
}

// Program types named in rules.
const (
	ProgramTypeHigherQual = "higher_qual_self_acc"
	ProgramTypeOther      = "other_program"
)

// LevelsOfEducation is the Program level of education code set (DEPR0003),
// from ASCED.
var LevelsOfEducation = []Option{
	{"cert_i", "Certificate I"},
	{"cert_ii", "Certificate II"},
	{"cert_iii", "Certificate III"},
	{"cert_iv", "Certificate IV"},
	{"dip", "Diploma"},
	{"adv_dip", "Advanced diploma"},
	{"assoc_deg", "Associate degree"},
	{"vocational_degree", "Vocational degree"},
	{"bach_deg_pass", "Bachelor degree (pass)"},
	{"bach_deg_honours", "Bachelor degree (honours)"},
	{"grad_cert", "Graduate certificate"},
	{"grad_dip", "Graduate diploma"},
	{"yr_10", "Year 10"},
	{"yr_11", "Year 11"},
	{"yr_12", "Year 12"},
	{"stmt_of_attainment", "Statement of attainment not identifiable by level"},
	{"bridging_enabling", "Bridging and enabling courses not identifiable by level"},
	{"other_non_award", "Other non-award courses"},
	{"edu_nec", "Education not elsewhere classified"},
}

// Levels allowed with an "other program" (BRDG00086), with a higher-level
// qualification (BRDG00087), and that must be vocational (BRDG00088).
var (
	levelsForOtherProgram = []string{"yr_12", "yr_11", "yr_10", "other_non_award", "stmt_of_attainment", "bridging_enabling", "edu_nec"}
	levelsForHigherQual   = []string{"dip", "assoc_deg", "adv_dip", "vocational_degree", "bach_deg_pass", "bach_deg_honours", "grad_cert", "grad_dip"}
	vocationalLevels      = []string{
		"adv_dip", "assoc_deg", "bach_deg_honours", "bach_deg_pass", "cert_i", "cert_ii", "cert_iii", "cert_iv",
		"dip", "grad_cert", "grad_dip", "vocational_degree", "yr_10", "yr_11", "yr_12",
	}
)

// OccupationNonVET is the Occupation identifier of a program with no
// occupational outcome.
const OccupationNonVET = "NONVET"

func label(opts []Option, value string) string {
	for _, o := range opts {
		if o.Value == value {
			return o.Label
		}
	}

	return value
}

func known(opts []Option, value string) bool {
	return slices.ContainsFunc(opts, func(o Option) bool { return o.Value == value })
}

// Details are the fields of a product that staff maintain. Empty strings
// and nil pointers mean "not recorded".
type Details struct {
	// Name is the Program or subject name (DEPR0009).
	Name string
	// ProgramType (DEPR0015), LevelOfEducation (DEPR0003) and
	// OccupationIdentifier (DEPR0001) apply to programs only.
	ProgramType          string
	LevelOfEducation     string
	OccupationIdentifier string
	// NominalHours (DEPR0005) is mandatory for a program.
	NominalHours *int
	// FieldOfEducation is the Program (DEPR0004, 4 digits) or Subject
	// (DEPR0002, 6 digits) field of education code.
	FieldOfEducation string
	// Vocational is the Vocational education indicator (DEPR0022).
	Vocational *bool
	// Active is false once the RTO no longer offers the product. Products
	// are never deleted.
	Active bool
}

// Product is one program or subject.
type Product struct {
	// ID is the Program UID (DEPR0023) or Subject UID (DEPR0027): created
	// with the product and never changed.
	ID   uuid.UUID
	Kind Kind
	// ReferenceNumber is the Program or subject reference number
	// (DEPR0011), as entered. It never changes.
	ReferenceNumber string
	Details
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ProgramTypeLabel is the program type for display.
func (p Product) ProgramTypeLabel() string { return label(ProgramTypes, p.ProgramType) }

// LevelOfEducationLabel is the level of education for display.
func (p Product) LevelOfEducationLabel() string { return label(LevelsOfEducation, p.LevelOfEducation) }

// VocationalLabel is the vocational education indicator for display: Yes,
// No, or empty when not recorded.
func (p Product) VocationalLabel() string {
	switch {
	case p.Vocational == nil:
		return ""
	case *p.Vocational:
		return "Yes"
	default:
		return "No"
	}
}

// HoursText is the nominal hours for display, or empty when not recorded.
func (p Product) HoursText() string {
	if p.NominalHours == nil {
		return ""
	}

	return strconv.Itoa(*p.NominalHours)
}

// Member is a subject within a program or, seen from the subject, a program
// that includes it.
type Member struct {
	Product Product
	// Core is false for an elective.
	Core bool
}

// Detail is a product with its offering, its subjects (for a program) or
// the programs that include it (for a subject), and the checks on its data.
type Detail struct {
	Product
	// OfferingID is the product's offering (ADR 0010).
	OfferingID uuid.UUID
	// ParentOfferingIDs are, for a subject, the offerings of the programs
	// that contain it: its offering's parent program offerings.
	ParentOfferingIDs []uuid.UUID
	Subjects          []Member
	PartOf            []Member
	Checks            []Check
}

// Offering is a program offering or subject offering: what enrolments are
// reported against (ADR 0010). There is one per product, created with it.
type Offering struct {
	// ID is the Program offering UID (DEPR0024) or Subject offering UID
	// (DEPR0026). It never changes.
	ID uuid.UUID
	// ProductID is the program's or subject's ID. It never changes.
	ProductID uuid.UUID
	Kind      Kind
	// ParentOfferingIDs are, for a subject offering, the offerings of the
	// programs that contain the subject (DEOF0003). Empty for a program.
	ParentOfferingIDs []uuid.UUID
}

// NewProduct is what is needed to add a product.
type NewProduct struct {
	Kind            Kind
	ReferenceNumber string
	Details
}

// Filter selects products to list.
type Filter struct {
	// Kind limits the list to one kind; empty means both.
	Kind Kind
	// Query matches part of the reference number or name, case ignored.
	Query string
	// IncludeInactive also lists products no longer offered.
	IncludeInactive bool
}

// MaxListed is the most products List returns. More than that is reported
// as truncated: narrow the filter.
const MaxListed = 500

// Limits from the standard, matching the database constraints.
const (
	maxName            = 100  // DEPR0009
	maxProgramHours    = 6000 // BRDG00089
	maxSubjectHours    = 1500 // BRDG00025
	warnProgramHours   = 3000 // BRDG00090
	reviewSubjectHours = 400  // BRDQ00012
	maxQuery           = 100
)

var (
	validReferenceNumber = regexp.MustCompile(`^[A-Za-z0-9]{1,25}$`) // DEPR0011
	validOccupation      = regexp.MustCompile(`^([1-8][0-9]{0,5}|GEN19|GEN20|NONVET)$`)
	digits4              = regexp.MustCompile(`^[0-9]{4}$`)
	digits6              = regexp.MustCompile(`^[0-9]{6}$`)
)

// Errors returned by the Service.
var (
	ErrNotFound          = errors.New("training product not found")
	ErrReferenceNumTaken = errors.New("a training product with this reference number already exists")
)

// ValidationError lists what is wrong with the input, by field name. The
// messages are written for the person entering the data and name the rule
// of the standard where there is one.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	keys := slices.Sorted(maps.Keys(e.Fields))
	parts := make([]string, len(keys))

	for i, k := range keys {
		parts[i] = k + ": " + e.Fields[k]
	}

	return "invalid training product: " + strings.Join(parts, "; ")
}

// problems collects field errors and turns them into a *ValidationError.
type problems map[string]string

func (p problems) add(field, msg string) {
	if _, ok := p[field]; !ok {
		p[field] = msg
	}
}

func (p problems) err() error {
	if len(p) == 0 {
		return nil
	}

	return &ValidationError{Fields: p}
}

// Field names, as used in forms, JSON and validation errors.
const (
	fieldKind         = "kind"
	fieldReference    = "reference_number"
	fieldName         = "name"
	fieldProgramType  = "program_type"
	fieldLevel        = "level_of_education"
	fieldHours        = "nominal_hours"
	fieldFoE          = "field_of_education"
	fieldOccupation   = "occupation_identifier"
	fieldVocational   = "vocational"
	fieldActive       = "active"
	fieldSubject      = "subject"
	fieldSubjectRef   = "subject_reference_number"
	fieldOffering     = "offering_id"
	ruleSuffixPattern = " (rule %s)."
)

func rule(id string) string { return fmt.Sprintf(ruleSuffixPattern, id) }

// NormaliseReferenceNumber trims a reference number. Its case is kept, but
// uniqueness ignores case.
func NormaliseReferenceNumber(ref string) string { return strings.TrimSpace(ref) }

// normaliseText trims text and collapses runs of white space.
func normaliseText(s string) string { return strings.Join(strings.Fields(s), " ") }

func (d Details) normalise() Details {
	d.Name = normaliseText(d.Name)
	d.ProgramType = strings.TrimSpace(d.ProgramType)
	d.LevelOfEducation = strings.TrimSpace(d.LevelOfEducation)
	d.OccupationIdentifier = strings.ToUpper(strings.TrimSpace(d.OccupationIdentifier))
	d.FieldOfEducation = strings.TrimSpace(d.FieldOfEducation)

	return d
}

// validate checks a whole product: each field, then the rules that relate
// fields to each other. Rules that need training.gov.au or NCVER reference
// data are not checked here; Checks reports what may be missing.
func validate(kind Kind, ref string, d Details) error {
	p := problems{}

	if !kind.Valid() {
		p.add(fieldKind, "Choose program or subject.")
	}

	switch {
	case ref == "" && kind == KindSubject:
		p.add(fieldReference, "Enter a reference number"+rule("BRDE00016"))
	case ref == "":
		p.add(fieldReference, "Enter a reference number"+rule("BRDG00044"))
	case !validReferenceNumber.MatchString(ref):
		p.add(fieldReference, "Use 1 to 25 letters and digits, such as BSB50120.")
	}

	switch {
	case d.Name == "":
		// The standard lets the name be blank when training.gov.au has it
		// (BRDG00038), but staff need it to recognise the product.
		p.add(fieldName, "Enter a name.")
	case !utf8.ValidString(d.Name) || strings.ContainsFunc(d.Name, unicode.IsControl):
		p.add(fieldName, "The name contains characters that are not allowed.")
	case utf8.RuneCountInString(d.Name) > maxName:
		p.add(fieldName, fmt.Sprintf("Enter a name of at most %d characters.", maxName))
	}

	if kind == KindSubject {
		for field, set := range map[string]bool{
			fieldProgramType: d.ProgramType != "", fieldLevel: d.LevelOfEducation != "", fieldOccupation: d.OccupationIdentifier != "",
		} {
			if set {
				p.add(field, "This applies to programs only.")
			}
		}
	}

	if d.ProgramType != "" && !known(ProgramTypes, d.ProgramType) {
		p.add(fieldProgramType, "Choose a program type.")
	}

	if d.LevelOfEducation != "" && !known(LevelsOfEducation, d.LevelOfEducation) {
		p.add(fieldLevel, "Choose a level of education.")
	}

	checkHours(p, kind, d.NominalHours)
	checkFieldOfEducation(p, kind, d.FieldOfEducation)

	if d.OccupationIdentifier != "" && !validOccupation.MatchString(d.OccupationIdentifier) {
		p.add(fieldOccupation, "Enter an OSCA occupation code of up to 6 digits, or GEN19, GEN20 or NONVET"+rule("BRDE00014"))
	}

	if kind == KindProgram {
		checkProgramRules(p, d)
	}

	return p.err()
}

func checkHours(p problems, kind Kind, hours *int) {
	switch {
	case hours == nil:
		if kind == KindProgram {
			p.add(fieldHours, "Enter the nominal hours: they are required for every program"+rule("BRDG00026"))
		}
	case *hours < 0:
		p.add(fieldHours, "Enter nominal hours of 0 or more.")
	case kind == KindProgram && *hours > maxProgramHours:
		p.add(fieldHours, fmt.Sprintf("A program's nominal hours cannot be over %d", maxProgramHours)+rule("BRDG00089"))
	case kind == KindSubject && *hours > maxSubjectHours:
		p.add(fieldHours, fmt.Sprintf("A subject's nominal hours cannot be over %d", maxSubjectHours)+rule("BRDG00025"))
	}
}

func checkFieldOfEducation(p problems, kind Kind, foe string) {
	switch {
	case foe == "":
	case kind == KindProgram && !digits4.MatchString(foe):
		p.add(fieldFoE, "Enter a 4-digit field of education code for a program"+rule("BRDE00036"))
	case kind == KindSubject && !digits6.MatchString(foe):
		p.add(fieldFoE, "Enter a 6-digit field of education code for a subject"+rule("BRDE00035"))
	}
}

// checkProgramRules applies the rules between a program's fields, where
// both fields are recorded.
func checkProgramRules(p problems, d Details) {
	if d.Vocational != nil && d.OccupationIdentifier != "" {
		switch {
		case *d.Vocational && d.OccupationIdentifier == OccupationNonVET:
			p.add(fieldOccupation, "A vocational program cannot have the occupation NONVET"+rule("BRDG00028"))
		case !*d.Vocational && d.OccupationIdentifier != OccupationNonVET:
			p.add(fieldOccupation, "A program that is not vocational must have the occupation NONVET"+rule("BRDG00099"))
		}
	}

	if d.LevelOfEducation != "" {
		switch {
		case d.ProgramType == ProgramTypeOther && !slices.Contains(levelsForOtherProgram, d.LevelOfEducation):
			p.add(fieldLevel, "An other program must be Year 10, 11 or 12, other non-award, a statement of attainment, "+
				"bridging and enabling, or education not elsewhere classified"+rule("BRDG00086"))
		case d.ProgramType == ProgramTypeHigherQual && !slices.Contains(levelsForHigherQual, d.LevelOfEducation):
			p.add(fieldLevel, "A higher-level qualification must be a diploma, advanced diploma, associate degree, "+
				"vocational degree, bachelor degree, graduate certificate or graduate diploma"+rule("BRDG00087"))
		}

		if d.Vocational != nil && !*d.Vocational && slices.Contains(vocationalLevels, d.LevelOfEducation) {
			p.add(fieldVocational, "A program at this level of education must be vocational"+rule("BRDG00088"))
		}
	}
}

// Severity says how a Check should be treated.
type Severity string

// Severities.
const (
	// SeverityWarning is a STARS warning or data quality rule: the data can
	// be reported, but should be reviewed.
	SeverityWarning Severity = "warning"
	// SeverityNeededUnlessListed marks a field STARS requires unless the
	// reference number is on training.gov.au (or, for a subject's hours, on
	// NCVER's list of agreed hours), which supplies it instead.
	SeverityNeededUnlessListed Severity = "needed_unless_listed"
)

// Check is something about a product's data to review before reporting.
type Check struct {
	Rule     string
	Severity Severity
	Field    string
	Message  string
}

// Checks reports the warnings and possibly missing fields of p. Rules that
// fail outright are enforced when data is saved, so they never appear here.
func Checks(p Product) []Check {
	var out []Check

	add := func(ruleID string, sev Severity, field, msg string) {
		out = append(out, Check{Rule: ruleID, Severity: sev, Field: field, Message: msg})
	}

	missing := func(ruleID, field, what string) {
		add(ruleID, SeverityNeededUnlessListed, field, what+" is needed unless the reference number is on training.gov.au.")
	}

	switch p.Kind {
	case KindProgram:
		if p.NominalHours != nil && *p.NominalHours >= warnProgramHours {
			add("BRDG00090", SeverityWarning, fieldHours, fmt.Sprintf("A program's nominal hours should be fewer than %d.", warnProgramHours))
		}

		if p.Vocational != nil && !*p.Vocational && p.ProgramType == ProgramTypeHigherQual {
			add("BRDG00098", SeverityWarning, fieldProgramType, "A higher-level qualification is expected to be vocational.")
		}

		if p.ProgramType == "" {
			missing("BRDG00045", fieldProgramType, "The program type")
		}

		if p.LevelOfEducation == "" {
			missing("BRDG00085", fieldLevel, "The level of education")
		}

		if p.FieldOfEducation == "" {
			missing("BRDG00084", fieldFoE, "The field of education")
		}

		if p.OccupationIdentifier == "" {
			missing("BRDG00029", fieldOccupation, "The occupation identifier")
		}

		if p.Vocational == nil {
			missing("BRDG00091", fieldVocational, "The vocational education indicator")
		}
	case KindSubject:
		if p.NominalHours == nil {
			add("BRDG00027", SeverityNeededUnlessListed, fieldHours,
				"Nominal hours are needed unless the subject is on NCVER's list of agreed hours.")
		} else if *p.NominalHours > reviewSubjectHours {
			add("BRDQ00012", SeverityWarning, fieldHours,
				fmt.Sprintf("NCVER's data quality checks flag submissions with too many subjects over %d nominal hours: check this is right.", reviewSubjectHours))
		}

		if p.FieldOfEducation == "" {
			missing("BRDG00167", fieldFoE, "The field of education")
		}

		if p.Vocational == nil {
			missing("BRDG00168", fieldVocational, "The vocational education indicator")
		}
	}

	return out
}

// likePattern turns a search query into an ILIKE pattern that matches it
// anywhere, with the wildcards % and _ and the escape \ taken literally.
func likePattern(query string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

	return "%" + r.Replace(query) + "%"
}
