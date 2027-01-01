//go:build rugaroo_prelude

package prelude

import (
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The fields a date's text may give, as MRI's Date._parse and Date._strptime name them (decision 637).
const (
	rbFYear = iota
	rbFMon
	rbFMday
	rbFYday
	rbFWday
	rbFCwyear
	rbFCweek
	rbFCwday
	rbFWnum0 // %U: weeks from Sunday
	rbFWnum1 // %W: weeks from Monday
	rbFJd
	rbFHour
	rbFMin
	rbFSec
	rbFNs
	rbFOffset
	rbFSeconds // %s and %Q, whole seconds since the epoch
	rbFCount
)

// rbDateFrags is what was read: a value per field, and which were given.
type rbDateFrags struct {
	v    [rbFCount]int
	has  [rbFCount]bool
	zone string
	bc   bool
	full bool // the year was written in full: 0-99 are those years
}

func (f *rbDateFrags) set(k, v int) { f.v[k], f.has[k] = v, true }

func (f *rbDateFrags) fill(k, v int) {
	if !f.has[k] {
		f.set(k, v)
	}
}

func (f *rbDateFrags) all(ks ...int) bool {
	for _, k := range ks {
		if !f.has[k] {
			return false
		}
	}
	return true
}

func (f *rbDateFrags) setZone(z string) {
	f.zone = z
	if of, ok := rbDateZoneOffset(z); ok {
		f.set(rbFOffset, of)
	}
}

const rbDateMonNames = `(jan|feb|mar|apr|may|jun|jul|aug|sep|oct|nov|dec)`
const rbDateEra = `(c(?:e|\.e\.)|b(?:ce|\.c\.e\.)|a(?:d|\.d\.)|b(?:c|\.c\.))?`

// The patterns of MRI's date_parse.c, in the order date__parse tries them.
var (
	rbDPNoise = regexp.MustCompile(`[^-+',./:@[:alnum:]\[\]]+`)
	rbDPDay   = regexp.MustCompile(`(?i)\b(sun|mon|tue|wed|thu|fri|sat)[^-/\d\s]*`)
	rbDPTime  = regexp.MustCompile(`(?i)(\d+\s*(?:(?::\s*\d+(?:\s*:\s*\d+(?:[,.]\d*)?)?|h(?:\s*\d+m?(?:\s*\d+s?)?)?)(?:\s*[ap](?:m\b|\.m\.))?|[ap](?:m\b|\.m\.)))` +
		`(?:\s*((?:gmt|utc?)?[-+]\d+(?:[,.:]\d+(?::\d+)?)?|[[:alpha:].\s]+(?:standard|daylight)\stime\b|[[:alpha:]]+(?:\sdst)?\b))?`)
	rbDPClock  = regexp.MustCompile(`(?i)^(\d+)\s*h?(?:\s*:?\s*(\d+)m?(?:\s*:?\s*(\d+)(?:[,.](\d*))?s?)?)?(?:\s*([ap])(?:m\b|\.m\.))?`)
	rbDPEu     = regexp.MustCompile(`(?i)('?\d+)[^-\d\s]*\s*` + rbDateMonNames + `[^-\d\s']*(?:\s*` + rbDateEra + `\s*('?-?\d+(?:(?:st|nd|rd|th)\b)?))?`)
	rbDPUs     = regexp.MustCompile(`(?i)\b` + rbDateMonNames + `[^-\d\s']*\s*('?\d+)[^-\d\s']*(?:\s*,?\s*` + rbDateEra + `\s*('?-?\d+))?`)
	rbDPIso    = regexp.MustCompile(`('?[-+]?\d+)-(\d+)-('?-?\d+)`)
	rbDPJis    = regexp.MustCompile(`(?i)\b([mtshr])(\d+)\.(\d+)\.(\d+)`)
	rbDPVms1   = regexp.MustCompile(`(?i)('?-?\d+)-` + rbDateMonNames + `[^-/.]*-('?-?\d+)`)
	rbDPVms2   = regexp.MustCompile(`(?i)\b` + rbDateMonNames + `[^-/.]*-('?-?\d+)(?:-('?-?\d+))?`)
	rbDPSla    = regexp.MustCompile(`('?-?\d+)/\s*('?\d+)(?:\D\s*('?-?\d+))?`)
	rbDPDot    = regexp.MustCompile(`('?-?\d+)\.\s*('?\d+)\.\s*('?-?\d+)`)
	rbDPWeek   = regexp.MustCompile(`(?i)\b(\d{2}|\d{4})?-?w(\d{2})(?:-?(\d))?\b`)
	rbDPWday   = regexp.MustCompile(`(?i)-w-(\d)\b`)
	rbDPMonDay = regexp.MustCompile(`--(\d{2})?-(\d{2})\b`)
	rbDPMonD   = regexp.MustCompile(`--(\d{2})(\d{2})?\b`)
	rbDPYday   = regexp.MustCompile(`\b(\d{2}|\d{4})-(\d{3})\b`)
	rbDPNoYday = regexp.MustCompile(`[,.](\d{2}|\d{4})-\d{3}\b`)
	rbDPYd     = regexp.MustCompile(`\b-(\d{3})\b`)
	rbDPNoYd   = regexp.MustCompile(`\d-\d{3}\b`)
	rbDPYear   = regexp.MustCompile(`'(\d+)\b`)
	rbDPMon    = regexp.MustCompile(`(?i)\b` + rbDateMonNames + `\S*`)
	rbDPMday   = regexp.MustCompile(`(?i)(\d+)(st|nd|rd|th)\b`)
	rbDPDigits = regexp.MustCompile(`(?i)([-+]?)(\d{2,14})(?:\s*t?\s*(\d{2,6})?(?:[,.](\d*))?)?(z\b|[-+]\d{1,4}\b|\[[-+]?\d[^\]]*\])?`)
	rbDPBc     = regexp.MustCompile(`(?i)\b(bc\b|bce\b|b\.c\.|b\.c\.e\.)`)
	rbDPFrac   = regexp.MustCompile(`^\s*(\d{1,2})\s*$`)
)

// rbDateTake is re's groups in *s, whose match a space replaces; a group that took no part is "".
func rbDateTake(s *string, re *regexp.Regexp) []string {
	at := re.FindStringSubmatchIndex(*s)
	if at == nil {
		return nil
	}
	g := make([]string, len(at)/2)
	for i := range g {
		if at[2*i] >= 0 {
			g[i] = (*s)[at[2*i]:at[2*i+1]]
		}
	}
	*s = (*s)[:at[0]] + " " + (*s)[at[1]:]
	return g
}

// rbDateDigits is the first number in s with its sign, and how many digits it has.
func rbDateDigits(s string) (n, digits int, signed bool) {
	i := strings.IndexAny(s, "+-0123456789")
	if i < 0 {
		return 0, 0, false
	}
	j := i
	if s[j] == '-' || s[j] == '+' {
		signed = true
		j++
	}
	k := j
	for k < len(s) && s[k] >= '0' && s[k] <= '9' {
		k++
	}
	return rbAtoi(strings.TrimPrefix(s[i:k], "+")), k - j, signed
}

// ymd is MRI's s3e: which of three numbers is the year, by an apostrophe or more than two digits, then the fields.
func (f *rbDateFrags) ymd(y, m, d string, bc bool) {
	long := func(s string) bool { return s != "" && (s[0] == '\'' || len(s) > 2) }
	if y != "" && m != "" && d == "" {
		y, m, d = d, y, m
	}
	if y == "" && long(d) {
		y, d = d, ""
	}
	if i := strings.IndexAny(y, "+-0123456789"); i >= 0 { // `3rd`: a day, not a year
		j := i + 1
		for j < len(y) && y[j] >= '0' && y[j] <= '9' {
			j++
		}
		if j < len(y) {
			y, d = d, y[i:j]
		}
	}
	if long(m) { // month first
		y, m, d = m, d, y
	}
	if long(d) {
		y, d = d, y
	}
	if y != "" {
		n, digits, signed := rbDateDigits(y)
		f.set(rbFYear, n)
		f.full = f.full || signed || digits > 2
	}
	f.bc = f.bc || bc
	if m != "" {
		n, _, _ := rbDateDigits(m)
		f.set(rbFMon, max(n, -n))
	}
	if d != "" {
		n, _, _ := rbDateDigits(d)
		f.set(rbFMday, max(n, -n))
	}
}

func rbDateIsBC(era string) bool { return era != "" && era[0]|32 == 'b' }

// rbDateParseFrags is MRI's Date._parse: free-form text read by the first date pattern that matches.
func rbDateParseFrags(text string) *rbDateFrags {
	if len(text) > 128 {
		panic(NewArgumentError(Ref(String("string length (" + strconv.Itoa(len(text)) + ") exceeds the limit 128"))))
	}
	s := rbDPNoise.ReplaceAllString(text, " ")
	f := &rbDateFrags{}
	if g := rbDateTake(&s, rbDPDay); g != nil {
		f.set(rbFWday, strings.Index("sunmontuewedthufrisat", strings.ToLower(g[1]))/3)
	}
	f.clock(&s)
	f.date(&s)
	if rbDateTake(&s, rbDPBc) != nil {
		f.bc = true
	}
	if f.has[rbFHour] != f.has[rbFMday] {
		if g := rbDPFrac.FindStringSubmatch(s); g != nil {
			if n := rbAtoi(g[1]); f.has[rbFHour] && n >= 1 && n <= 31 {
				f.set(rbFMday, n)
			} else if f.has[rbFMday] && n <= 24 {
				f.set(rbFHour, n)
			}
		}
	}
	for _, k := range []int{rbFYear, rbFCwyear} {
		switch y := f.v[k]; {
		case !f.has[k]:
		case f.bc:
			f.v[k] = 1 - y
		case !f.full && y >= 0 && y < 69:
			f.v[k] += 2000
		case !f.full && y >= 69 && y < 100:
			f.v[k] += 1900
		}
	}
	return f
}

func (f *rbDateFrags) clock(s *string) {
	g := rbDateTake(s, rbDPTime)
	if g == nil {
		return
	}
	if g[2] != "" {
		f.setZone(g[2])
	}
	c := rbDPClock.FindStringSubmatch(g[1])
	if c == nil {
		return
	}
	h := rbAtoi(c[1])
	if c[5] != "" {
		h %= 12
		if c[5][0]|32 == 'p' {
			h += 12
		}
	}
	f.set(rbFHour, h)
	for i, k := range []int{rbFMin, rbFSec} {
		if c[2+i] != "" {
			f.set(k, rbAtoi(c[2+i]))
		}
	}
	if c[4] != "" {
		f.set(rbFNs, rbDateFracNs(c[4]))
	}
}

// date reads the first of the date patterns that matches.
func (f *rbDateFrags) date(s *string) {
	mon := func(name string) string { return strconv.Itoa(rbMonthByName(name)) }
	if g := rbDateTake(s, rbDPEu); g != nil {
		f.ymd(g[4], mon(g[2]), g[1], rbDateIsBC(g[3]))
	} else if g := rbDateTake(s, rbDPUs); g != nil {
		f.ymd(g[4], mon(g[1]), g[2], rbDateIsBC(g[3]))
	} else if g := rbDateTake(s, rbDPIso); g != nil {
		f.ymd(g[1], g[2], g[3], false)
	} else if g := rbDateTake(s, rbDPJis); g != nil {
		y, _ := rbJISEraYear(strings.ToUpper(g[1]), rbAtoi(g[2]))
		f.set(rbFYear, y)
		f.set(rbFMon, rbAtoi(g[3]))
		f.set(rbFMday, rbAtoi(g[4]))
	} else if g := rbDateTake(s, rbDPVms1); g != nil {
		f.ymd(g[3], mon(g[2]), g[1], false)
	} else if g := rbDateTake(s, rbDPVms2); g != nil {
		f.ymd(g[3], mon(g[1]), g[2], false)
	} else if g := rbDateTake(s, rbDPSla); g != nil {
		f.ymd(g[1], g[2], g[3], false)
	} else if g := rbDateTake(s, rbDPDot); g != nil {
		f.ymd(g[1], g[2], g[3], false)
	} else if !f.isoShort(s) {
		f.lonePart(s)
	}
}

// isoShort reads ISO 8601's week dates, days of a year and dates without a year.
func (f *rbDateFrags) isoShort(s *string) bool {
	put := func(g []string, ks ...int) bool {
		for i, k := range ks {
			if g != nil && g[i+1] != "" {
				f.set(k, rbAtoi(g[i+1]))
			}
		}
		return g != nil
	}
	return put(rbDateTake(s, rbDPWeek), rbFCwyear, rbFCweek, rbFCwday) ||
		put(rbDateTake(s, rbDPWday), rbFCwday) ||
		put(rbDateTake(s, rbDPMonDay), rbFMon, rbFMday) ||
		put(rbDateTake(s, rbDPMonD), rbFMon, rbFMday) ||
		!rbDPNoYday.MatchString(*s) && put(rbDateTake(s, rbDPYday), rbFYear, rbFYday) ||
		!rbDPNoYd.MatchString(*s) && put(rbDateTake(s, rbDPYd), rbFYday)
}

func (f *rbDateFrags) lonePart(s *string) {
	if g := rbDateTake(s, rbDPYear); g != nil {
		f.set(rbFYear, rbAtoi(g[1]))
	} else if g := rbDateTake(s, rbDPMon); g != nil {
		f.set(rbFMon, rbMonthByName(g[1]))
	} else if g := rbDateTake(s, rbDPMday); g != nil {
		f.set(rbFMday, rbAtoi(g[1]))
	} else if g := rbDateTake(s, rbDPDigits); g != nil {
		f.digits(g[1], g[2], g[3], g[4], g[5])
	}
}

// digits is MRI's parse_ddd: a run of digits split by its length, then a time of digits, a fraction and a zone.
func (f *rbDateFrags) digits(sign, run, clock, frac, zone string) {
	neg := 1
	if sign == "-" {
		neg = -1
	}
	split := func(s string, fields ...int) { // fields of two digits from the end, the first what is left
		for _, k := range fields {
			from := max(len(s)-2, 0)
			if k == rbFYear || k == rbFYday {
				from = 0
			}
			if s == "" {
				return
			}
			n := rbAtoi(s[from:])
			if k == rbFYear {
				n *= neg
			}
			f.set(k, n)
			s = s[:from]
		}
	}
	switch n := len(run); {
	case clock == "" && frac != "": // `235959.5`: a time
		split(run, rbFSec, rbFMin, rbFHour, rbFMday, rbFMon, rbFYear)
		f.full = f.full || n == 14
	case n == 2:
		split(run, rbFMday)
	case n == 4 || n == 6:
		split(run, rbFMday, rbFMon, rbFYear)
	case n == 3 || n == 5 || n == 7:
		split(run[n-3:], rbFYday)
		split(run[:n-3], rbFYear)
	case n%2 == 0: // 8, 10, 12, 14
		split(run[:8], rbFMday, rbFMon, rbFYear)
		for i, k := range []int{rbFHour, rbFMin, rbFSec} {
			if n >= 10+2*i {
				split(run[8+2*i:10+2*i], k)
			}
		}
		f.full = true
	}
	for i, k := range []int{rbFHour, rbFMin, rbFSec} {
		if len(clock)%2 == 0 && len(clock) >= 2+2*i {
			f.set(k, rbAtoi(clock[2*i:2+2*i]))
		}
	}
	if frac != "" {
		f.set(rbFNs, rbDateFracNs(frac))
	}
	if zone == "" {
		return
	}
	if zone[0] == '[' {
		zone = zone[1 : len(zone)-1]
		off, name, named := strings.Cut(zone, ":")
		if off[0] >= '0' && off[0] <= '9' {
			off = "+" + off
		}
		f.setZone(off)
		if named {
			f.zone = name
		}
		return
	}
	f.setZone(zone)
}

// rbDateTables are the ways a date is given, each with the fields it takes, the largest first (MRI's rt_complete_frags).
var rbDateTables = [...]struct {
	kind   string
	fields []int
}{
	{"time", nil},
	{"civil", []int{rbFYear, rbFMon, rbFMday}},
	{"ordinal", []int{rbFYear, rbFYday}},
	{"jd", []int{rbFJd}},
	{"commercial", []int{rbFCwyear, rbFCweek, rbFCwday}},
	{"wday", []int{rbFWday}},
	{"wnum0", []int{rbFYear, rbFWnum0, rbFWday}},
	{"wnum1", []int{rbFYear, rbFWnum1, rbFWday}},
	{"", []int{rbFCwyear, rbFCweek, rbFWday}},
	{"", []int{rbFYear, rbFWnum0, rbFCwday}},
	{"", []int{rbFYear, rbFWnum1, rbFCwday}},
}

// complete gives the fields that are missing: those larger than the largest given are today's, the rest the first there
// is. clock is a DateTime's, of which a time alone is today's.
func (f *rbDateFrags) complete(clock bool) {
	if f.has[rbFSeconds] {
		p := rbDateAt(f.v[rbFSeconds]+rbJDEpoch*86400, 0, f.v[rbFOffset])
		f.set(rbFJd, p.jd)
		f.set(rbFHour, p.df/3600)
		f.set(rbFMin, p.df%3600/60)
		f.set(rbFSec, p.df%60)
	}
	best, most, whole := "", 0, true // the way that fits best
	times := 0
	for _, k := range []int{rbFHour, rbFMin, rbFSec} {
		if f.has[k] {
			times++
		}
	}
	for _, t := range rbDateTables {
		n := times
		for _, k := range t.fields {
			if f.has[k] {
				n++
			}
		}
		if n > most {
			best, most, whole = t.kind, n, n == len(t.fields)+3
		}
	}
	if best == "time" && clock {
		f.fill(rbFJd, rbDateNow().jd)
	}
	if most > 0 && best != "" && !whole {
		today := rbDateNow()
		t := rbJDTime(today.jd)
		cwyear, cweek := t.ISOWeek()
		now := map[int]int{rbFYear: t.Year(), rbFMon: int(t.Month()), rbFMday: t.Day(), rbFCwyear: cwyear, rbFCweek: cweek, rbFCwday: (today.jd % 7) + 1}
		fill := func(fields ...int) {
			for _, k := range fields {
				if f.has[k] {
					return
				}
				f.set(k, now[k])
			}
		}
		switch best {
		case "civil":
			fill(rbFYear, rbFMon, rbFMday)
			f.fill(rbFMon, 1)
			f.fill(rbFMday, 1)
		case "ordinal":
			fill(rbFYear)
			f.fill(rbFYday, 1)
		case "commercial":
			fill(rbFCwyear, rbFCweek, rbFCwday)
			f.fill(rbFCweek, 1)
			f.fill(rbFCwday, 1)
		case "wday":
			f.set(rbFJd, today.jd-int(t.Weekday())+f.v[rbFWday])
		case "wnum0":
			fill(rbFYear)
			f.fill(rbFWnum0, 0)
			f.fill(rbFWday, 0)
		case "wnum1":
			fill(rbFYear)
			f.fill(rbFWnum1, 0)
			f.fill(rbFWday, 1)
		}
	}
	if f.v[rbFSec] == 60 { // a leap second; 61 and up are an invalid date
		f.v[rbFSec] = 59
	}
}

// rbOrdinalJD, rbCommercialJD and rbWeeknumJD validate a day of a year, an ISO week's day and a %U or %W week's day
// (negative ones count from the end) and return its day number.
func rbOrdinalJD(y, d int) (int, bool) {
	first, _ := rbCivilJD(y, 1, 1)
	if d < 0 {
		next, _ := rbCivilJD(y+1, 1, 1)
		d += next - first + 1
	}
	return first + d - 1, d > 0 && rbJDTime(first+d-1).Year() == y
}

func rbCommercialJD(y, w, d int) (int, bool) {
	monday := func(y int) int {
		jd, _ := rbCivilJD(y, 1, 4)
		return jd - jd%7
	}
	if d < 0 {
		d += 8
	}
	if w < 0 {
		w += (monday(y+1)-monday(y))/7 + 1
	}
	jd := monday(y) + (w-1)*7 + d - 1
	gy, gw := rbJDTime(jd).ISOWeek()
	return jd, gy == y && gw == w && d >= 1 && d <= 7
}

func rbWeeknumJD(y, w, d, first int) (int, bool) {
	sixth, _ := rbCivilJD(y, 1, 7)
	jd := sixth - (sixth-first+1)%7 - 7 + 7*w + d
	return jd, w >= 0 && d >= 0 && d <= 6 && rbJDTime(jd).Year() == y
}

// jd is the day the fields name: the first of MRI's ways that has all it takes and is a date (rt__valid_date_frags_p).
func (f *rbDateFrags) jd() (int, bool) {
	v := &f.v
	if f.has[rbFJd] {
		return v[rbFJd], true
	}
	if f.all(rbFYday, rbFYear) {
		if jd, ok := rbOrdinalJD(v[rbFYear], v[rbFYday]); ok {
			return jd, true
		}
	}
	if f.all(rbFMday, rbFMon, rbFYear) {
		if jd, ok := rbCivilJD(v[rbFYear], v[rbFMon], v[rbFMday]); ok {
			return jd, true
		}
	}
	cwday, wday, anyDay := v[rbFCwday], v[rbFWday], f.has[rbFCwday] || f.has[rbFWday]
	if !f.has[rbFCwday] {
		cwday = (wday+6)%7 + 1
	}
	if !f.has[rbFWday] {
		wday = cwday % 7
	}
	if anyDay && f.all(rbFCweek, rbFCwyear) {
		if jd, ok := rbCommercialJD(v[rbFCwyear], v[rbFCweek], cwday); ok {
			return jd, true
		}
	}
	if anyDay && f.all(rbFWnum0, rbFYear) {
		if jd, ok := rbWeeknumJD(v[rbFYear], v[rbFWnum0], wday, 0); ok {
			return jd, true
		}
	}
	if anyDay && f.all(rbFWnum1, rbFYear) {
		return rbWeeknumJD(v[rbFYear], v[rbFWnum1], (wday+6)%7, 1)
	}
	return 0, false
}

// rbDateOfFrags is the Date the fields name.
func rbDateOfFrags(f *rbDateFrags) rbDateParts {
	if !f.has[rbFYday] || !f.has[rbFYear] {
		f.complete(false)
	}
	jd, ok := f.jd()
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateParts{jd: jd}
}

// rbDateTimeOfFrags is the DateTime the fields name.
func rbDateTimeOfFrags(f *rbDateFrags) rbDateParts {
	f.complete(true)
	jd, ok := f.jd()
	if !ok {
		panic(rbDateInvalid())
	}
	of := f.v[rbFOffset]
	if of < -86400 || of > 86400 {
		of = 0
	}
	t := rbJDTime(jd)
	return rbDateTimeOf(t.Year(), int(t.Month()), t.Day(), f.v[rbFHour], f.v[rbFMin], f.v[rbFSec], f.v[rbFNs], of)
}

// rbDateStrptime is Date.strptime.
func rbDateStrptime(s, format string) rbDateParts {
	f, ok := rbStrptimeFrags(s, format)
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateOfFrags(f)
}

// rbDateTimeStrptime is DateTime.strptime.
func rbDateTimeStrptime(s, format string) rbDateParts {
	f, ok := rbStrptimeFrags(s, format)
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateTimeOfFrags(f)
}

// rbStrptimeComposites spells out the composite directives; "%%" maps to itself so an escaped "%%T" is not expanded as %T.
var rbStrptimeComposites = strings.NewReplacer("%F", "%Y-%m-%d", "%D", "%m/%d/%y", "%x", "%m/%d/%y", "%T", "%H:%M:%S", "%X", "%H:%M:%S",
	"%R", "%H:%M", "%r", "%I:%M:%S %p", "%c", "%a %b %e %H:%M:%S %Y", "%v", "%e-%b-%Y", "%+", "%a %b %e %H:%M:%S %Z %Y", "%%", "%%")

var rbStrptimeZone = regexp.MustCompile(`(?i)^((?:gmt|utc?)?[-+]\d+(?:[,.:]\d+(?::\d+)?)?|[[:alpha:].\s]+(?:standard|daylight)\s+time\b|[[:alpha:]]+(?:\s+dst)?\b)`)

// rbStrptimer reads s from i by one format.
type rbStrptimer struct {
	f        *rbDateFrags
	s        string
	i        int
	century  int
	hasCent  bool
	pm, ampm bool
}

// number reads up to most digits, after a sign where signed.
func (p *rbStrptimer) number(most int, signed bool) (int, bool) {
	from := p.i
	if signed && p.i < len(p.s) && (p.s[p.i] == '-' || p.s[p.i] == '+') {
		p.i++
	}
	at := p.i
	for p.i < len(p.s) && p.i-at < most && p.s[p.i] >= '0' && p.s[p.i] <= '9' {
		p.i++
	}
	n, err := strconv.Atoi(strings.TrimPrefix(p.s[from:p.i], "+"))
	return n, err == nil
}

// field reads a number of two digits (three for a day of the year) from least to most into field k.
func (p *rbStrptimer) field(k, digits, least, most int) bool {
	n, ok := p.number(digits, false)
	p.f.set(k, n)
	return ok && n >= least && n <= most
}

func (p *rbStrptimer) spaces() {
	for p.i < len(p.s) && strings.IndexByte(" \t\n\v\f\r", p.s[p.i]) >= 0 {
		p.i++
	}
}

func (p *rbStrptimer) blank() {
	if p.i < len(p.s) && p.s[p.i] == ' ' {
		p.i++
	}
}

// name reads one of the names of three letters in list, or its full form, and answers its place.
func (p *rbStrptimer) name(full func(int) string, n int) (int, bool) {
	rest := strings.ToLower(p.s[p.i:])
	for i := range n {
		name := strings.ToLower(full(i))
		for _, w := range []string{name, name[:3]} {
			if strings.HasPrefix(rest, w) {
				p.i += len(w)
				return i, true
			}
		}
	}
	return 0, false
}

// rbStrptimeDigits reports a format whose next directive reads a number, before which a year takes four digits only.
func rbStrptimeDigits(format string) bool {
	if format == "" {
		return false
	}
	if format[0] >= '0' && format[0] <= '9' {
		return true
	}
	if format[0] != '%' || len(format) < 2 {
		return false
	}
	c := format[1]
	if (c == 'E' || c == 'O') && len(format) > 2 {
		c = format[2]
	}
	return strings.IndexByte("CdeFGgHIjkLlMmNQRrSsTUuVvWwXxYy0123456789", c) >= 0
}

// rbStrptimeFrags is MRI's Date._strptime: false when s does not fit format. What follows in s is ignored, as Date.strptime does.
func rbStrptimeFrags(s, format string) (*rbDateFrags, bool) {
	format = rbStrptimeComposites.Replace(format)
	p := &rbStrptimer{f: &rbDateFrags{}, s: s}
	for i := 0; i < len(format); i++ {
		c := format[i]
		if strings.IndexByte(" \t\n\v\f\r", c) >= 0 {
			p.spaces()
			continue
		}
		if c == '%' && i+1 < len(format) {
			i++
			for format[i] == ':' && i+1 < len(format) { // %:z
				i++
			}
			if (format[i] == 'E' || format[i] == 'O') && i+1 < len(format) {
				i++
			}
			if !p.directive(format[i], format[i+1:]) {
				return nil, false
			}
			continue
		}
		if p.i >= len(s) || s[p.i] != c {
			return nil, false
		}
		p.i++
	}
	if p.ampm && p.f.has[rbFHour] {
		p.f.v[rbFHour] %= 12
		if p.pm {
			p.f.v[rbFHour] += 12
		}
	}
	if p.hasCent {
		for _, k := range []int{rbFYear, rbFCwyear} {
			if p.f.has[k] {
				p.f.v[k] += p.century * 100
			}
		}
	}
	return p.f, true
}

func (p *rbStrptimer) directive(c byte, next string) bool {
	f := p.f
	switch c {
	case 'Y', 'G':
		k, most := rbFYear, 1<<20
		if c == 'G' {
			k = rbFCwyear
		}
		if rbStrptimeDigits(next) {
			most = 4
		}
		n, ok := p.number(most, true)
		f.set(k, n)
		return ok
	case 'y', 'g':
		k := rbFYear
		if c == 'g' {
			k = rbFCwyear
		}
		ok := p.field(k, 2, 0, 99)
		if !p.hasCent {
			p.century, p.hasCent = 20, true
			if f.v[k] >= 69 {
				p.century = 19
			}
		}
		return ok
	case 'C':
		most := 1 << 20
		if rbStrptimeDigits(next) {
			most = 2
		}
		n, ok := p.number(most, true)
		p.century, p.hasCent = n, true
		return ok
	case 'm':
		return p.field(rbFMon, 2, 1, 12)
	case 'd', 'e':
		p.blank()
		return p.field(rbFMday, 2, 1, 31)
	case 'j':
		return p.field(rbFYday, 3, 1, 366)
	case 'b', 'B', 'h':
		m, ok := p.name(func(i int) string { return time.Month(i + 1).String() }, 12)
		f.set(rbFMon, m+1)
		return ok
	case 'a', 'A':
		d, ok := p.name(func(i int) string { return time.Weekday(i).String() }, 7)
		f.set(rbFWday, d)
		return ok
	case 'U':
		return p.field(rbFWnum0, 2, 0, 53)
	case 'W':
		return p.field(rbFWnum1, 2, 0, 53)
	case 'V':
		return p.field(rbFCweek, 2, 1, 53)
	case 'u':
		return p.field(rbFCwday, 1, 1, 7)
	case 'w':
		return p.field(rbFWday, 1, 0, 6)
	case 'n', 't':
		p.spaces()
		return true
	}
	return p.clockDirective(c, next)
}

func (p *rbStrptimer) clockDirective(c byte, next string) bool {
	f := p.f
	switch c {
	case 'H', 'k':
		p.blank()
		return p.field(rbFHour, 2, 0, 24)
	case 'I', 'l':
		p.blank()
		return p.field(rbFHour, 2, 1, 12)
	case 'M':
		return p.field(rbFMin, 2, 0, 59)
	case 'S':
		return p.field(rbFSec, 2, 0, 60)
	case 'L', 'N':
		most := 1 << 20
		if rbStrptimeDigits(next) {
			most = map[byte]int{'L': 3, 'N': 9}[c]
		}
		at := p.i
		_, ok := p.number(most, false)
		ok = ok || p.i > at // more digits than an int holds
		f.set(rbFNs, rbDateFracNs(p.s[at:p.i]))
		return ok
	case 'p', 'P':
		rest := strings.ToLower(p.s[p.i:min(len(p.s), p.i+4)])
		for _, w := range []string{"am", "pm", "a.m.", "p.m."} {
			if strings.HasPrefix(rest, w) {
				p.i += len(w)
				p.pm, p.ampm = w[0] == 'p', true
				return true
			}
		}
		return false
	case 'z', 'Z':
		z := rbStrptimeZone.FindString(p.s[p.i:])
		p.i += len(z)
		f.setZone(z)
		return z != ""
	case 's', 'Q':
		n, ok := p.number(19, true)
		if c == 'Q' {
			f.set(rbFNs, ((n%1000)+1000)%1000*1e6)
			n = (n - ((n%1000)+1000)%1000) / 1000
		}
		f.set(rbFSeconds, n)
		return ok
	case '%':
		if p.i < len(p.s) && p.s[p.i] == '%' {
			p.i++
			return true
		}
		return false
	}
	lit := "%" + string(c) // no directive: itself
	if strings.HasPrefix(p.s[p.i:], lit) {
		p.i += len(lit)
		return true
	}
	return false
}
