package students

import (
	"errors"
	"fmt"
	"maps"
	"net/mail"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Student records follow the VET Information Standard 1.0.0 (ADR 0012).
// Element IDs (DESH...., DELN....) and business rule IDs (BRD.....) below
// refer to it.

// Option is one value of a code set, with its label for display.
type Option struct {
	Value string
	Label string
}

// Genders is the Gender code set (DESH0011).
var Genders = []Option{
	{"female", "Woman or female"},
	{"male", "Man or male"},
	{"non_binary", "Non-binary"},
	{"different_term", "I use a different term"},
	{"prefer_not_to_answer", "Prefer not to answer"},
}

// DateAccuracies is the Date of birth accuracy code set (DESH0044).
var DateAccuracies = []Option{
	{AccuracyDay, "Year, month and day"},
	{"year_month_only", "Year and month only (day estimated)"},
	{"year_only", "Year only (day and month estimated)"},
}

// AccuracyDay is the accuracy of a date of birth known in full.
const AccuracyDay = "year_month_day"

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

// Details are the fields of a student that staff maintain. Empty strings
// and nil pointers mean "not recorded".
type Details struct {
	// StudentIdentifier (DESH0030_02) is the RTO's number for the student.
	// When adding a student, leave it empty to have one assigned.
	StudentIdentifier string
	// PersonTitle (DESH0021), such as Ms or Dr.
	PersonTitle string
	// FirstGivenName (DESH0010), OtherGivenName (DESH0019) and FamilyName
	// (DESH0009). A student with one name has a first given name or a
	// family name only.
	FirstGivenName string
	OtherGivenName string
	FamilyName     string
	// DateOfBirth (DESH0002) is a date at midnight UTC.
	DateOfBirth *time.Time
	// DateOfBirthAccuracy (DESH0044) is required with a date of birth.
	DateOfBirthAccuracy string
	// Gender (DESH0011).
	Gender string
	// USI is the Unique student identifier (DESH0030_06), in upper case.
	USI string
	// USIExempt is an individual exemption from the Student Identifiers
	// Registrar, reported as INDIV. Staff must have sighted the letter.
	USIExempt bool
	// EmailPrimary (DELN0009) and EmailSecondary (DELN0033).
	EmailPrimary   string
	EmailSecondary string
	// HomePhone, MobilePhone and WorkPhone (DELN0031_01, _02, _03), as
	// entered.
	HomePhone   string
	MobilePhone string
	WorkPhone   string
}

// Student is one student.
type Student struct {
	// ID is the Student UID (DESH0045): created with the student and never
	// changed.
	ID uuid.UUID
	Details
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Name is the student's name for display: given names then family name.
func (s Student) Name() string {
	return strings.Join(slices.DeleteFunc([]string{s.FirstGivenName, s.OtherGivenName, s.FamilyName},
		func(n string) bool { return n == "" }), " ")
}

// SortName is the student's name for lists: family name first.
func (s Student) SortName() string {
	given := strings.TrimSpace(s.FirstGivenName + " " + s.OtherGivenName)

	switch {
	case s.FamilyName == "":
		return given
	case given == "":
		return s.FamilyName
	default:
		return s.FamilyName + ", " + given
	}
}

// GenderLabel is the gender for display.
func (s Student) GenderLabel() string { return label(Genders, s.Gender) }

// DateOfBirthText is the date of birth for display, such as 5 March 2001,
// or empty when not recorded.
func (s Student) DateOfBirthText() string {
	if s.DateOfBirth == nil {
		return ""
	}

	return s.DateOfBirth.Format("2 January 2006")
}

// DateOfBirthAccuracyLabel is the accuracy of the date of birth for
// display.
func (s Student) DateOfBirthAccuracyLabel() string {
	return label(DateAccuracies, s.DateOfBirthAccuracy)
}

// Detail is a student with the checks on their data.
type Detail struct {
	Student
	Checks []Check
}

// Filter selects students to list.
type Filter struct {
	// Query matches part of a name or student identifier, or a whole USI,
	// case ignored.
	Query string
}

// MaxListed is the most students List returns. More than that is reported
// as truncated: narrow the search.
const MaxListed = 200

// Limits from the standard, matching the database constraints.
const (
	maxIdentifier = 10 // DESH0030_02
	maxTitle      = 4  // DESH0021
	maxName       = 40 // DESH0010, DESH0019, DESH0009
	maxEmail      = 80 // BRDG00332, BRDG00333
	maxPhone      = 20 // DELN0031
	maxQuery      = 100
	usiLength     = 10
)

// earliestBirth is the earliest date of birth accepted, to catch mistyped
// years.
var earliestBirth = time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC)

var (
	// validIdentifier is printable ASCII, no leading or trailing space.
	validIdentifier = regexp.MustCompile(`^[!-~]([ -~]{0,8}[!-~])?$`)
	validUSI        = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	// forbiddenNameWords are the words BRDE00009, BRDE00011 and BRDE00015
	// refuse in a name.
	forbiddenNameWords = regexp.MustCompile(`(?i)(^|[^\pL])(deceased|n/a|null|do not mail|do not use)($|[^\pL])`)
	phoneChars         = regexp.MustCompile(`^[0-9()+, \t]+$`)
)

// forbiddenNameChars are the characters the same rules refuse.
const forbiddenNameChars = "%@#$*"

// Errors returned by the Service.
var (
	ErrNotFound          = errors.New("student not found")
	ErrIdentifierTaken   = errors.New("another student has this student identifier")
	ErrUSITaken          = errors.New("another student has this USI")
	errNoFreeIdentifiers = errors.New("could not find a free student identifier")
)

// ValidationError lists what is wrong with the input, by field name. The
// messages are written for the person entering the data and name the rule
// of the standard where there is one. They never repeat the value entered.
type ValidationError struct {
	Fields map[string]string
}

func (e *ValidationError) Error() string {
	keys := slices.Sorted(maps.Keys(e.Fields))
	parts := make([]string, len(keys))

	for i, k := range keys {
		parts[i] = k + ": " + e.Fields[k]
	}

	return "invalid student: " + strings.Join(parts, "; ")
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

// Field names, as used in forms, JSON, validation errors and audit events.
const (
	fieldIdentifier     = "student_identifier"
	fieldTitle          = "person_title"
	fieldFirstName      = "first_given_name"
	fieldOtherName      = "other_given_name"
	fieldFamilyName     = "family_name"
	fieldDateOfBirth    = "date_of_birth"
	fieldDateAccuracy   = "date_of_birth_accuracy"
	fieldGender         = "gender"
	fieldUSI            = "usi"
	fieldUSIExempt      = "usi_exempt"
	fieldEmailPrimary   = "email_primary"
	fieldEmailSecondary = "email_secondary"
	fieldHomePhone      = "home_phone"
	fieldMobilePhone    = "mobile_phone"
	fieldWorkPhone      = "work_phone"
)

func rule(id string) string { return fmt.Sprintf(" (rule %s).", id) }

// normaliseText trims text and collapses runs of white space.
func normaliseText(s string) string { return strings.Join(strings.Fields(s), " ") }

// NormaliseUSI puts a USI in upper case without spaces.
func NormaliseUSI(s string) string {
	return strings.ToUpper(strings.Join(strings.Fields(s), ""))
}

func (d Details) normalise() Details {
	d.StudentIdentifier = strings.TrimSpace(d.StudentIdentifier)
	d.PersonTitle = normaliseText(d.PersonTitle)
	d.FirstGivenName = normaliseText(d.FirstGivenName)
	d.OtherGivenName = normaliseText(d.OtherGivenName)
	d.FamilyName = normaliseText(d.FamilyName)
	d.DateOfBirthAccuracy = strings.TrimSpace(d.DateOfBirthAccuracy)
	d.Gender = strings.TrimSpace(d.Gender)
	d.USI = NormaliseUSI(d.USI)
	d.EmailPrimary = strings.TrimSpace(d.EmailPrimary)
	d.EmailSecondary = strings.TrimSpace(d.EmailSecondary)
	d.HomePhone = strings.TrimSpace(d.HomePhone)
	d.MobilePhone = strings.TrimSpace(d.MobilePhone)
	d.WorkPhone = strings.TrimSpace(d.WorkPhone)

	if d.DateOfBirth != nil {
		t := time.Date(d.DateOfBirth.Year(), d.DateOfBirth.Month(), d.DateOfBirth.Day(), 0, 0, 0, 0, time.UTC)
		d.DateOfBirth = &t
	}

	return d
}

// validate checks a student's details, each field and then the rules that
// relate fields to each other. An empty student identifier is allowed only
// when one is to be assigned (assign). today is the current date, for the
// date of birth.
func validate(d Details, assign bool, today time.Time) error {
	p := problems{}

	switch {
	case d.StudentIdentifier == "" && assign:
	case d.StudentIdentifier == "":
		p.add(fieldIdentifier, "Enter a student identifier"+rule("BRDG00113"))
	case !validIdentifier.MatchString(d.StudentIdentifier):
		p.add(fieldIdentifier, fmt.Sprintf("Use up to %d letters, digits and punctuation, such as 100234.", maxIdentifier))
	case d.USI != "" && strings.EqualFold(d.StudentIdentifier, d.USI):
		p.add(fieldIdentifier, "The student identifier cannot be the student's USI"+rule("BRDG00114"))
	}

	checkText(p, fieldTitle, "The title", d.PersonTitle, maxTitle)
	checkName(p, fieldFirstName, "first given name", "BRDE00011", d.FirstGivenName)
	checkName(p, fieldOtherName, "other given name", "BRDE00015", d.OtherGivenName)
	checkName(p, fieldFamilyName, "family name", "BRDE00009", d.FamilyName)

	if d.FirstGivenName == "" && d.FamilyName == "" {
		p.add(fieldFamilyName, "Enter a family name or first given name, or both"+rule("BRDE00010"))
	}

	if d.OtherGivenName != "" && d.FirstGivenName == "" {
		p.add(fieldFirstName, "Enter a first given name: there is an other given name"+rule("BRDG00226"))
	}

	switch {
	case d.DateOfBirth == nil:
		if d.DateOfBirthAccuracy != "" {
			p.add(fieldDateOfBirth, "Enter the date of birth, or leave its accuracy blank.")
		}
	case d.DateOfBirth.Before(earliestBirth):
		p.add(fieldDateOfBirth, "Enter a date of birth from 1900 onwards.")
	case d.DateOfBirth.After(today):
		p.add(fieldDateOfBirth, "The date of birth cannot be in the future.")
	case d.DateOfBirthAccuracy == "":
		p.add(fieldDateAccuracy, "Say how accurate the date of birth is"+rule("BRDG00006"))
	}

	if d.DateOfBirthAccuracy != "" && !known(DateAccuracies, d.DateOfBirthAccuracy) {
		p.add(fieldDateAccuracy, "Choose how accurate the date of birth is.")
	}

	if d.Gender != "" && !known(Genders, d.Gender) {
		p.add(fieldGender, "Choose a gender from the list.")
	}

	switch {
	case d.USI != "" && d.USIExempt:
		p.add(fieldUSI, "Leave the USI blank for a student with an individual exemption.")
	case d.USI != "" && !validUSI.MatchString(d.USI):
		p.add(fieldUSI, fmt.Sprintf("Enter the %d letters and digits of the USI", usiLength)+rule("BRDG00197"))
	}

	checkEmail(p, fieldEmailPrimary, d.EmailPrimary, "BRDG00332")
	checkEmail(p, fieldEmailSecondary, d.EmailSecondary, "BRDG00333")
	checkText(p, fieldHomePhone, "The home phone number", d.HomePhone, maxPhone)
	checkText(p, fieldMobilePhone, "The mobile phone number", d.MobilePhone, maxPhone)
	checkText(p, fieldWorkPhone, "The work phone number", d.WorkPhone, maxPhone)

	return p.err()
}

// checkText checks free text is printable and not too long.
func checkText(p problems, field, what, s string, maxLen int) {
	switch {
	case s == "":
	case !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl):
		p.add(field, what+" contains characters that are not allowed.")
	case utf8.RuneCountInString(s) > maxLen:
		p.add(field, fmt.Sprintf("%s can be at most %d characters.", what, maxLen))
	}
}

func checkName(p problems, field, what, ruleID, s string) {
	checkText(p, field, "The "+what, s, maxName)

	switch {
	case s == "":
	case strings.ContainsAny(s, forbiddenNameChars):
		p.add(field, "The "+what+" cannot contain %, @, #, $ or *"+rule(ruleID))
	case forbiddenNameWords.MatchString(s):
		p.add(field, "The "+what+" cannot contain 'deceased', 'N/A', 'NULL', 'do not mail' or 'do not use'. "+
			"Leave it blank if the student does not have one"+rule(ruleID))
	}
}

func checkEmail(p problems, field, s, ruleID string) {
	if s == "" {
		return
	}

	if utf8.RuneCountInString(s) > maxEmail {
		p.add(field, fmt.Sprintf("Enter an email address of at most %d characters", maxEmail)+rule(ruleID))

		return
	}

	// A bare address only: no display name, no angle brackets.
	a, err := mail.ParseAddress(s)
	if err != nil || a.Address != s || a.Name != "" || !strings.Contains(s[strings.LastIndexByte(s, '@')+1:], ".") {
		p.add(field, "Enter an email address such as name@example.com.")
	}
}

// Severity says how a Check should be treated.
type Severity string

// Severities.
const (
	// SeverityWarning is a STARS warning or data quality rule: the data can
	// be reported, but should be reviewed.
	SeverityWarning Severity = "warning"
	// SeverityNeededLater is something STARS will need before the student
	// completes, but not to start.
	SeverityNeededLater Severity = "needed_later"
)

// Check is something about a student's data to review before reporting.
type Check struct {
	Rule     string
	Severity Severity
	Field    string
	Message  string
	// Students are, for a possible duplicate, the other students.
	Students []Ref
}

// Ref identifies another student without their personal details.
type Ref struct {
	ID                uuid.UUID
	StudentIdentifier string
}

// Checks reports the warnings about s that need no other students. Rules
// that fail outright are enforced when data is saved, so they never appear
// here. The Service adds possible duplicates.
func Checks(s Student) []Check {
	var out []Check

	add := func(ruleID string, sev Severity, field, msg string) {
		out = append(out, Check{Rule: ruleID, Severity: sev, Field: field, Message: msg})
	}

	if s.USI == "" && !s.USIExempt {
		add("BRDG00196", SeverityNeededLater, fieldUSI,
			"No USI is recorded. It is needed before a certificate or statement of attainment is issued.")
	}

	if s.HomePhone != "" && !validPhone(s.HomePhone, false) {
		add("BRDE00012", SeverityWarning, fieldHomePhone, "The home phone number is not in an Australian format, such as 08 8123 4567.")
	}

	if s.MobilePhone != "" && !validPhone(s.MobilePhone, true) {
		add("BRDE00013", SeverityWarning, fieldMobilePhone, "The mobile phone number is not in an Australian mobile format, such as 0412 345 678.")
	}

	if s.WorkPhone != "" && !validPhone(s.WorkPhone, false) {
		add("BRDE00032", SeverityWarning, fieldWorkPhone, "The work phone number is not in an Australian format, such as 08 8123 4567.")
	}

	return out
}

// validPhone applies the format STARS checks (BRDE00012, BRDE00013,
// BRDE00032): digits with ( ) + , space or tab; then 61 and 9 more digits,
// or 0 and 9 more digits, starting 2, 3, 4, 7 or 8 after the prefix (only 4
// for a mobile).
func validPhone(s string, mobile bool) bool {
	if !phoneChars.MatchString(s) {
		return false
	}

	digits := strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}

		return -1
	}, s)

	var rest string

	switch {
	case strings.HasPrefix(digits, "61") && len(digits) == 11:
		rest = digits[2:]
	case strings.HasPrefix(digits, "0") && len(digits) == 10:
		rest = digits[1:]
	default:
		return false
	}

	if mobile {
		return rest[0] == '4'
	}

	return strings.ContainsRune("23478", rune(rest[0]))
}

// likePattern turns a search query into an ILIKE pattern that matches it
// anywhere, with the wildcards % and _ and the escape \ taken literally.
func likePattern(query string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

	return "%" + r.Replace(query) + "%"
}
