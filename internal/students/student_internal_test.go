package students

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

// All names and numbers here are synthetic.

var testToday = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

func day(y int, m time.Month, d int) *time.Time {
	t := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)

	return &t
}

func validStudent() Details {
	return Details{
		StudentIdentifier: "100001", PersonTitle: "Ms", FirstGivenName: "Testa", OtherGivenName: "Mae",
		FamilyName: "Synthetic", DateOfBirth: day(2001, time.March, 5), DateOfBirthAccuracy: AccuracyDay,
		Gender: "female", USI: "ABCDE12345", EmailPrimary: "testa@example.com",
		MobilePhone: "0412 345 678", HomePhone: "(08) 8123 4567", WorkPhone: "+61 2 9876 5432",
	}
}

func TestValidateAcceptsCompleteAndMinimalStudents(t *testing.T) {
	t.Parallel()

	for name, d := range map[string]Details{
		"complete":              validStudent(),
		"family name only":      {StudentIdentifier: "A-1", FamilyName: "Mononym"},
		"first name only":       {StudentIdentifier: "A-2", FirstGivenName: "Mononym"},
		"exempt":                {StudentIdentifier: "A-3", FamilyName: "Exempt", USIExempt: true},
		"year only":             {StudentIdentifier: "A-4", FamilyName: "Estimate", DateOfBirth: day(1980, 1, 1), DateOfBirthAccuracy: "year_only"},
		"born today":            {StudentIdentifier: "A-5", FamilyName: "Newborn", DateOfBirth: &testToday, DateOfBirthAccuracy: AccuracyDay},
		"name with null in it":  {StudentIdentifier: "A-6", FamilyName: "Nullarbor", FirstGivenName: "Deceasey"},
		"apostrophe and hyphen": {StudentIdentifier: "A-7", FamilyName: "O'Test-Smith"},
	} {
		if err := validate(d.normalise(), false, testToday); err != nil {
			t.Errorf("%s: validate() = %v", name, err)
		}
	}
}

func TestValidateRules(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		change func(*Details)
		field  string
		rule   string
	}{
		{"no identifier", func(d *Details) { d.StudentIdentifier = "" }, fieldIdentifier, "BRDG00113"},
		{"identifier too long", func(d *Details) { d.StudentIdentifier = "12345678901" }, fieldIdentifier, ""},
		{"identifier not ASCII", func(d *Details) { d.StudentIdentifier = "10é" }, fieldIdentifier, ""},
		{"identifier is the USI", func(d *Details) { d.StudentIdentifier = "abcde12345" }, fieldIdentifier, "BRDG00114"},
		{"title too long", func(d *Details) { d.PersonTitle = "Professor" }, fieldTitle, ""},
		{"no names", func(d *Details) { d.FirstGivenName, d.OtherGivenName, d.FamilyName = "", "", "" }, fieldFamilyName, "BRDE00010"},
		{"other name without first", func(d *Details) { d.FirstGivenName = "" }, fieldFirstName, "BRDG00226"},
		{"family name deceased", func(d *Details) { d.FamilyName = "Synthetic (Deceased)" }, fieldFamilyName, "BRDE00009"},
		{"first name N/A", func(d *Details) { d.FirstGivenName = "n/a" }, fieldFirstName, "BRDE00011"},
		{"other name do not use", func(d *Details) { d.OtherGivenName = "DO NOT USE" }, fieldOtherName, "BRDE00015"},
		{"family name NULL", func(d *Details) { d.FamilyName = "NULL" }, fieldFamilyName, "BRDE00009"},
		{"family name with @", func(d *Details) { d.FamilyName = "Syn@thetic" }, fieldFamilyName, "BRDE00009"},
		{"name too long", func(d *Details) { d.FamilyName = strings.Repeat("a", 41) }, fieldFamilyName, ""},
		{"name with control character", func(d *Details) { d.FamilyName = "Syn\x00thetic" }, fieldFamilyName, ""},
		{"born in the future", func(d *Details) { d.DateOfBirth = day(2026, 12, 25) }, fieldDateOfBirth, ""},
		{"born before 1900", func(d *Details) { d.DateOfBirth = day(1899, 12, 31) }, fieldDateOfBirth, ""},
		{"date without accuracy", func(d *Details) { d.DateOfBirthAccuracy = "" }, fieldDateAccuracy, "BRDG00006"},
		{"accuracy without date", func(d *Details) { d.DateOfBirth = nil }, fieldDateOfBirth, ""},
		{"unknown accuracy", func(d *Details) { d.DateOfBirthAccuracy = "decade" }, fieldDateAccuracy, ""},
		{"unknown gender", func(d *Details) { d.Gender = "F" }, fieldGender, ""},
		{"USI too short", func(d *Details) { d.USI = "ABC123" }, fieldUSI, "BRDG00197"},
		{"USI with punctuation", func(d *Details) { d.USI = "ABCDE-1234" }, fieldUSI, "BRDG00197"},
		{"USI and exemption", func(d *Details) { d.USIExempt = true }, fieldUSI, ""},
		{"email too long", func(d *Details) { d.EmailPrimary = strings.Repeat("a", 70) + "@example.com" }, fieldEmailPrimary, "BRDG00332"},
		{"email without at", func(d *Details) { d.EmailSecondary = "testa.example.com" }, fieldEmailSecondary, ""},
		{"email with display name", func(d *Details) { d.EmailPrimary = "Testa <testa@example.com>" }, fieldEmailPrimary, ""},
		{"email without domain dot", func(d *Details) { d.EmailPrimary = "testa@localhost" }, fieldEmailPrimary, ""},
		{"phone too long", func(d *Details) { d.HomePhone = strings.Repeat("1", 21) }, fieldHomePhone, ""},
	}

	for _, tt := range tests {
		d := validStudent()
		tt.change(&d)

		err := validate(d.normalise(), false, testToday)

		var verr *ValidationError
		if !errors.As(err, &verr) {
			t.Errorf("%s: validate() = %v, want a *ValidationError", tt.name, err)

			continue
		}

		msg, ok := verr.Fields[tt.field]
		if !ok {
			t.Errorf("%s: no problem with %s; got %v", tt.name, tt.field, verr.Fields)

			continue
		}

		if tt.rule != "" && !strings.Contains(msg, tt.rule) {
			t.Errorf("%s: message %q does not cite %s", tt.name, msg, tt.rule)
		}
	}
}

func TestValidateAllowsAssigningAnIdentifier(t *testing.T) {
	t.Parallel()

	d := validStudent()
	d.StudentIdentifier = ""

	if err := validate(d, true, testToday); err != nil {
		t.Errorf("validate(assign) = %v", err)
	}
}

func TestValidationMessagesNeverRepeatTheValue(t *testing.T) {
	t.Parallel()

	d := Details{
		StudentIdentifier: "zzzzzzzzzzzzzz", FirstGivenName: "Qwerty@", FamilyName: "Asdfgh NULL",
		USI: "plokij", EmailPrimary: "mnbvcx", HomePhone: strings.Repeat("9", 30),
	}

	err := validate(d.normalise(), false, testToday)
	if err == nil {
		t.Fatal("validate() = nil")
	}

	for _, v := range []string{"zzzz", "Qwerty", "Asdfgh", "PLOKIJ", "plokij", "mnbvcx", "9999"} {
		if strings.Contains(err.Error(), v) {
			t.Errorf("error %q repeats the value %q", err, v)
		}
	}
}

func TestNormalise(t *testing.T) {
	t.Parallel()

	got := Details{
		StudentIdentifier: " 100001 ", FirstGivenName: "  Testa   Mae ", USI: "abcde 12345",
		EmailPrimary: " testa@example.com ", DateOfBirth: ptrTime(time.Date(2001, 3, 5, 13, 30, 0, 0, time.FixedZone("ACST", 34200))),
	}.normalise()

	if got.StudentIdentifier != "100001" || got.FirstGivenName != "Testa Mae" || got.USI != "ABCDE12345" ||
		got.EmailPrimary != "testa@example.com" || !got.DateOfBirth.Equal(*day(2001, 3, 5)) {
		t.Errorf("normalise() = %+v", got)
	}
}

func ptrTime(t time.Time) *time.Time { return &t }

func TestValidPhone(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		number string
		mobile bool
		want   bool
	}{
		{"0412 345 678", true, true},
		{"+61 412 345 678", true, true},
		{"61412345678", true, true},
		{"(08) 8123 4567", false, true},
		{"+61 2 9876 5432", false, true},
		{"0412345678", false, true}, // a mobile is a valid home number
		{"08 8123 4567", true, false},
		{"0512 345 678", false, false},
		{"0412 345 67", true, false},
		{"0412-345-678", true, false},
		{"1300 123 456", false, false},
		{"+64 21 123 4567", true, false},
	} {
		if got := validPhone(tt.number, tt.mobile); got != tt.want {
			t.Errorf("validPhone(%q, mobile=%v) = %v, want %v", tt.number, tt.mobile, got, tt.want)
		}
	}
}

func rulesOf(cs []Check) []string {
	out := make([]string, len(cs))
	for i, c := range cs {
		out[i] = c.Rule
	}

	return out
}

func TestChecks(t *testing.T) {
	t.Parallel()

	if got := rulesOf(Checks(Student{Details: validStudent()})); len(got) != 0 {
		t.Errorf("complete student: checks %v, want none", got)
	}

	d := validStudent()
	d.USI, d.HomePhone, d.MobilePhone, d.WorkPhone = "", "12345", "08 8123 4567", "abc"

	want := []string{"BRDG00196", "BRDE00012", "BRDE00013", "BRDE00032"}
	if got := rulesOf(Checks(Student{Details: d})); !slices.Equal(got, want) {
		t.Errorf("checks %v, want %v", got, want)
	}

	d.USIExempt = true
	if got := rulesOf(Checks(Student{Details: d})); slices.Contains(got, "BRDG00196") {
		t.Errorf("exempt student: checks %v include BRDG00196", got)
	}
}

func TestChangedFields(t *testing.T) {
	t.Parallel()

	a := validStudent()
	b := a
	b.FamilyName, b.DateOfBirth, b.USIExempt, b.USI = "Changed", day(2001, 3, 6), true, ""

	want := []string{fieldFamilyName, fieldDateOfBirth, fieldUSI, fieldUSIExempt}
	if got := changedFields(a, b); !slices.Equal(got, want) {
		t.Errorf("changedFields() = %v, want %v", got, want)
	}

	same := a
	same.DateOfBirth = day(2001, 3, 5) // a different pointer to the same date

	if got := changedFields(a, same); len(got) != 0 {
		t.Errorf("changedFields(same) = %v, want none", got)
	}
}

func TestNames(t *testing.T) {
	t.Parallel()

	for _, tt := range []struct {
		d          Details
		name, sort string
	}{
		{validStudent(), "Testa Mae Synthetic", "Synthetic, Testa Mae"},
		{Details{FamilyName: "Mononym"}, "Mononym", "Mononym"},
		{Details{FirstGivenName: "Mononym"}, "Mononym", "Mononym"},
	} {
		s := Student{Details: tt.d}
		if s.Name() != tt.name || s.SortName() != tt.sort {
			t.Errorf("Name() = %q, SortName() = %q; want %q, %q", s.Name(), s.SortName(), tt.name, tt.sort)
		}
	}
}

func TestCodeSetsMatchTheStandard(t *testing.T) {
	t.Parallel()

	// The migration's CHECK constraints list the same values; this guards
	// the Go side against duplicates or blanks.
	for name, set := range map[string][]Option{"genders": Genders, "accuracies": DateAccuracies} {
		seen := map[string]bool{}

		for _, o := range set {
			if o.Value == "" || o.Label == "" || seen[o.Value] {
				t.Errorf("%s: bad or duplicate option %+v", name, o)
			}

			seen[o.Value] = true
		}
	}

	if len(Genders) != 5 || len(DateAccuracies) != 3 {
		t.Errorf("%d genders and %d accuracies; the standard has 5 and 3", len(Genders), len(DateAccuracies))
	}
}
