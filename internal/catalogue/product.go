package catalogue

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Kind is the kind of a training product.
type Kind string

// The kinds of training product in the catalogue.
const (
	KindQualification Kind = "qualification"
	KindUnit          Kind = "unit"
	KindSkillSet      Kind = "skill_set"
)

// Kinds lists every kind, in display order.
func Kinds() []Kind { return []Kind{KindQualification, KindUnit, KindSkillSet} }

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool { return slices.Contains(Kinds(), k) }

// Label is k for display.
func (k Kind) Label() string {
	switch k {
	case KindQualification:
		return "Qualification"
	case KindUnit:
		return "Unit of competency"
	case KindSkillSet:
		return "Skill set"
	default:
		return string(k)
	}
}

// HasUnits reports whether products of kind k are made up of units.
func (k Kind) HasUnits() bool { return k == KindQualification || k == KindSkillSet }

// Product is one training product.
type Product struct {
	// ID is created with the product and never changes (STARS relies on it).
	ID uuid.UUID
	// Code is the national code, such as a qualification or unit code. It
	// never changes.
	Code  string
	Title string
	// Kind never changes.
	Kind Kind
	// Active is false once the RTO no longer offers the product. Products
	// are never deleted.
	Active    bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// Member is a unit within a qualification or skill set, or, seen from the
// unit, a product that includes it.
type Member struct {
	Product Product
	// Core is false for an elective unit of a qualification. Every unit of a
	// skill set is core.
	Core bool
}

// Detail is a product with its units (for a qualification or skill set) or
// the products that include it (for a unit).
type Detail struct {
	Product
	Units  []Member
	PartOf []Member
}

// NewProduct is what is needed to add a product.
type NewProduct struct {
	Code  string
	Title string
	Kind  Kind
}

// Changes are the editable fields of a product. Nil leaves a field as it is.
type Changes struct {
	Title  *string
	Active *bool
}

// Filter selects products to list.
type Filter struct {
	// Kind limits the list to one kind; empty means every kind.
	Kind Kind
	// Query matches part of the code or title, case ignored.
	Query string
	// IncludeInactive also lists products no longer offered.
	IncludeInactive bool
}

// MaxListed is the most products List returns. More than that is reported
// as truncated: narrow the filter.
const MaxListed = 500

// Limits on input, matching the database constraints.
const (
	maxTitle = 200
	maxQuery = 100
)

var validCode = regexp.MustCompile(`^[A-Z0-9]{3,12}$`)

// Errors returned by the Service.
var (
	ErrNotFound  = errors.New("training product not found")
	ErrCodeTaken = errors.New("a training product with this code already exists")
)

// ValidationError lists what is wrong with the input, by field name. The
// messages are written for the person entering the data.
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

// NormaliseCode trims a code and makes it upper case, as codes are written.
func NormaliseCode(code string) string { return strings.ToUpper(strings.TrimSpace(code)) }

func checkCode(p problems, code string) {
	if !validCode.MatchString(code) {
		p.add("code", "Enter a code of 3 to 12 letters and digits, such as BSB50120.")
	}
}

// normaliseTitle trims a title and collapses runs of white space.
func normaliseTitle(title string) string { return strings.Join(strings.Fields(title), " ") }

func checkTitle(p problems, title string) {
	switch {
	case title == "":
		p.add("title", "Enter a title.")
	case !utf8.ValidString(title) || strings.ContainsFunc(title, unicode.IsControl):
		p.add("title", "The title contains characters that are not allowed.")
	case utf8.RuneCountInString(title) > maxTitle:
		p.add("title", fmt.Sprintf("Enter a title of at most %d characters.", maxTitle))
	}
}

// validate normalises n and reports what is wrong with it.
func (n NewProduct) validate() (NewProduct, error) {
	n.Code = NormaliseCode(n.Code)
	n.Title = normaliseTitle(n.Title)

	p := problems{}
	checkCode(p, n.Code)
	checkTitle(p, n.Title)

	if !n.Kind.Valid() {
		p.add("kind", "Choose a kind of training product.")
	}

	return n, p.err()
}

// apply returns cur with c applied, the names of the fields that changed,
// and what is wrong with the changes.
func (c Changes) apply(cur Product) (Product, []string, error) {
	p := problems{}

	var changed []string

	if c.Title != nil {
		title := normaliseTitle(*c.Title)
		checkTitle(p, title)

		if title != cur.Title {
			cur.Title = title
			changed = append(changed, "title")
		}
	}

	if c.Active != nil && *c.Active != cur.Active {
		cur.Active = *c.Active
		changed = append(changed, "active")
	}

	return cur, changed, p.err()
}

// likePattern turns a search query into an ILIKE pattern that matches it
// anywhere, with the wildcards % and _ and the escape \ taken literally.
func likePattern(query string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

	return "%" + r.Replace(query) + "%"
}
