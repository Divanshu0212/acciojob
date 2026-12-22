package incident

import (
	"fmt"
	"regexp"
	"strings"
)

var deskUser = regexp.MustCompile(`\S+ \(Dellivery desk\)`)

// share is the report as plain text for an email to the brand. It leaves out
// what only concerns us: the follow-up for engineering, links, and shipments
// of other brands.
func share(r Report) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	section := func(title string) { p("\n%s", strings.ToUpper(title)) }

	p("Shipment %s (%s)", r.AWB, r.Brand)
	p("Checked on %s IST", sayTime(r.GeneratedAt))
	section("Summary")
	p("%s", r.Headline)
	p("%s", r.Summary)

	if len(r.Steps) > 0 {
		section("What was said and done")
		p("Times are in IST. TMS is our delivery system.")
	}
	for _, s := range r.Steps {
		line := fmt.Sprintf("- %s: %s", sayTime(s.At), s.Title)
		if s.Value != "" {
			line += ": " + s.Value
		}
		if s.Quote != "" {
			line += " “" + s.Quote + "”"
		}
		if s.Hidden != "" {
			line += " (" + strings.TrimSuffix(s.Hidden, ".") + ")"
		}
		p("%s", line)
		if s.Note != "" {
			p("  %s", s.Note)
		}
	}
	if r.Mismatch != nil {
		asked := "Asked for"
		if r.Mismatch.Unclear {
			asked = "Could mean"
		}
		p("\nNote: %s %s: %s. Confirmed: %s.", r.Mismatch.Text, asked, r.Mismatch.Asked, r.Mismatch.Confirmed)
	}

	section("Why")
	p("%s.", r.Cause.Title)
	for _, e := range r.Cause.Evidence {
		p("- %s: %s", sayTime(*e.At), e.Text)
	}
	for _, a := range r.Cause.Also {
		p("- Also: %s", a)
	}
	p("- %s", r.TMS.Text)

	section("Other shipments")
	p("%s", r.Others.Text)
	if r.Others.State == OthersCompared {
		p("Found: %s.", plural(r.Others.Count, "shipment", "shipments"))
		own := 0
		for _, o := range r.Others.Items {
			if o.Brand == r.Brand {
				own++
				p("- %s: %s", o.AWB, o.Text)
			}
		}
		if r.Others.Count > 0 && own == 0 {
			p("None of the ones listed here belongs to %s.", r.Brand)
		}
	}

	section("Next")
	p("%s", r.Next.open)
	// Which of our people pressed the button is not the brand's business.
	return deskUser.ReplaceAllString(strings.TrimSpace(b.String()), "Dellivery desk") + "\n"
}
