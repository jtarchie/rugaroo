//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"cmp"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// rbJDEpoch is the Julian Day Number of 1970-01-01.
const rbJDEpoch = 2440588

func rbJDTime(jd int) time.Time {
	return time.Unix(int64(jd-rbJDEpoch)*86400, 0).UTC()
}

func rbMonthDays(y, m int) int {
	return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

// rbCivilJD validates y-m-d (negative m and d count from the end, as MRI) and returns its day number.
func rbCivilJD(y, m, d int) (int, bool) {
	if m < 0 {
		m += 13
	}
	if m < 1 || m > 12 {
		return 0, false
	}
	if d < 0 {
		d += rbMonthDays(y, m) + 1
	}
	if d < 1 || d > rbMonthDays(y, m) {
		return 0, false
	}
	secs := time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC).Unix()
	days := secs / 86400
	if secs%86400 != 0 && secs < 0 {
		days--
	}
	return int(days) + rbJDEpoch, true
}

// rbAtoi is a regexp group's digits as an int; "" (an absent optional group) is 0.
func rbAtoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}

// rbDateParts is a Date's state (decision 133): local civil day, seconds and ns into it, UTC offset in seconds.
type rbDateParts struct{ jd, df, sf, of int }

func rbDateInvalid() any { return NewDate_Error(Ref(String("invalid date"))) }

func rbDateGet(d *Date) rbDateParts {
	return rbDateParts{int(d.jd), int(d.df), int(d.sf), int(d.of)}
}

func rbNewDate(p rbDateParts) *Date {
	return &Date{jd: Integer(p.jd), df: Integer(p.df), sf: Integer(p.sf), of: Integer(p.of)}
}

func rbNewDateTime(p rbDateParts) *DateTime {
	x := &DateTime{}
	d := x._Date()
	d.jd, d.df, d.sf, d.of = Integer(p.jd), Integer(p.df), Integer(p.sf), Integer(p.of)
	return x
}

// abs is the instant as UTC seconds since jd 0's midnight, plus nanoseconds.
func (p rbDateParts) abs() (sec, ns int) {
	return p.jd*86400 + p.df - p.of, p.sf
}

// rbDateAt is the instant sec/ns seen at offset of.
func rbDateAt(sec, ns, of int) rbDateParts {
	sec += ns / 1e9
	ns %= 1e9
	if ns < 0 {
		sec, ns = sec-1, ns+1e9
	}
	l := sec + of
	jd := l / 86400
	if l%86400 < 0 {
		jd--
	}
	return rbDateParts{jd, l - jd*86400, ns, of}
}

func rbDateCivil(y, m, d int) rbDateParts {
	jd, ok := rbCivilJD(y, m, d)
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateParts{jd: jd}
}

// rbDateTimeOf wraps negative h/mi/s and turns 24:00:00 into the next day, as MRI.
func rbDateTimeOf(y, m, d, h, mi, s, ns, of int) rbDateParts {
	jd, ok := rbCivilJD(y, m, d)
	if h < 0 {
		h += 24
	}
	if mi < 0 {
		mi += 60
	}
	if s < 0 {
		s += 60
	}
	if !ok || h < 0 || h > 24 || mi < 0 || mi > 59 || s < 0 || s > 59 || h == 24 && (mi > 0 || s > 0 || ns > 0) {
		panic(rbDateInvalid())
	}
	if h == 24 {
		jd, h = jd+1, 0
	}
	return rbDateParts{jd, h*3600 + mi*60 + s, ns, of}
}

// rbDateRat is an Integer, Float or Rational as an exact fraction.
func rbDateRat(v any, what string) *big.Rat {
	r := new(big.Rat)
	switch v := rbUnbox(v).(type) {
	case Integer:
		r.SetInt64(int64(v))
	case Float:
		if r.SetFloat64(float64(v)) == nil {
			panic(NewFloatDomainError(Ref(String(strconv.FormatFloat(float64(v), 'g', -1, 64)))))
		}
	case *Rational:
		r.Set(&v.v)
	default:
		panic(rbConvError(v, what))
	}
	return r
}

// rbDateSplit is r units of unit nanoseconds as whole seconds and leftover nanoseconds, floored.
func rbDateSplit(r *big.Rat, unit int64) (sec, ns int) {
	n := new(big.Rat).Mul(r, new(big.Rat).SetInt64(unit))
	q := new(big.Int).Div(n.Num(), n.Denom())
	s, rem := new(big.Int).DivMod(q, big.NewInt(1e9), new(big.Int))
	return int(s.Int64()), int(rem.Int64())
}

// rbDateSecArg is DateTime.new's seconds argument (Integer, Float or Rational).
func rbDateSecArg(v any) (sec, ns int) {
	if i, ok := rbUnbox(v).(Integer); ok {
		return int(i), 0
	}
	return rbDateSplit(rbDateRat(v, "Integer"), 1e9)
}

// rbDateAddDays is p moved by n days (Integer, Float or Rational).
func rbDateAddDays(p rbDateParts, n any) rbDateParts {
	sec, ns := p.abs()
	if i, ok := rbUnbox(n).(Integer); ok {
		return rbDateAt(sec+int(i)*86400, ns, p.of)
	}
	dsec, dns := rbDateSplit(rbDateRat(n, "Integer"), 86400e9)
	return rbDateAt(sec+dsec, ns+dns, p.of)
}

// rbDateAddMonths is p moved n months, the day clamped to the target month's end, as MRI.
func rbDateAddMonths(p rbDateParts, n int) rbDateParts {
	t := rbJDTime(p.jd)
	ms := t.Year()*12 + int(t.Month()) - 1 + n
	y, m := ms/12, ms%12+1
	if ms < 0 && ms%12 != 0 {
		y, m = (ms-11)/12, ms-((ms-11)/12)*12+1
	}
	p.jd, _ = rbCivilJD(y, m, min(t.Day(), rbMonthDays(y, m)))
	return p
}

func rbDateCmp(a, b *Date) int {
	as, an := rbDateGet(a).abs()
	bs, bn := rbDateGet(b).abs()
	if c := cmp.Compare(as, bs); c != 0 {
		return c
	}
	return cmp.Compare(an, bn)
}

// rbDateMinus is a - b in days, exactly.
func rbDateMinus(a, b *Date) *Rational {
	as, an := rbDateGet(a).abs()
	bs, bn := rbDateGet(b).abs()
	num := new(big.Int).Mul(big.NewInt(int64(as-bs)), big.NewInt(1e9))
	num.Add(num, big.NewInt(int64(an-bn)))
	out := &Rational{}
	out.v.SetFrac(num, big.NewInt(86400e9))
	return out
}

func rbDateHash(d *Date) Integer {
	s, ns := rbDateGet(d).abs()
	return Integer(s*1000003 ^ ns)
}

// rbDateZoneName is an offset as MRI's DateTime#zone prints it: "+09:00".
func rbDateZoneName(of int) string {
	sign := '+'
	if of < 0 {
		sign, of = '-', -of
	}
	return fmt.Sprintf("%c%02d:%02d", sign, of/3600, of%3600/60)
}

// rbDateGoTime is p as a Go time in a fixed zone named like its offset, so %Z prints "+09:00".
func rbDateGoTime(p rbDateParts) time.Time {
	sec, ns := p.abs()
	return time.Unix(int64(sec-rbJDEpoch*86400), int64(ns)).In(time.FixedZone(rbDateZoneName(p.of), p.of))
}

func rbDateFromGoTime(t time.Time) rbDateParts {
	_, of := t.Zone()
	return rbDateAt(int(t.Unix())+rbJDEpoch*86400, t.Nanosecond(), of)
}

// rbDateQ is a %Q directive (with rbStrftime's numeric flags and width), a %+ (Date's composite), or a %% to skip.
var rbDateQ = regexp.MustCompile(`%%|%([-0_^#]*)(\d*)Q|%\+`)

// rbDateStrftime is Date#strftime: Time's directives plus %Q (milliseconds since the epoch) and %+.
func rbDateStrftime(p rbDateParts, format string) string {
	t := rbDateGoTime(p)
	if strings.ContainsAny(format, "Q+") {
		format = rbDateQ.ReplaceAllStringFunc(format, func(m string) string {
			if m == "%%" {
				return m
			}
			if m == "%+" {
				return "%a %b %e %H:%M:%S %Z %Y"
			}
			g := rbDateQ.FindStringSubmatch(m)
			s, width, pad := strconv.FormatInt(t.UnixMilli(), 10), rbAtoi(g[2]), "0"
			switch {
			case strings.Contains(g[1], "-"):
				width = 0
			case strings.Contains(g[1], "_"):
				pad = " "
			}
			return strings.Repeat(pad, max(0, width-len(s))) + s
		})
	}
	return rbStrftime(t, format, false, false)
}

// rbDateFrac is n digits of p's second fraction after a dot, or "" for n <= 0.
func rbDateFrac(p rbDateParts, n int) string {
	if n <= 0 {
		return ""
	}
	s := fmt.Sprintf("%09d", p.sf)
	for len(s) < n {
		s += "0"
	}
	return "." + s[:n]
}

// rbDateInspect is MRI's Date/DateTime#inspect, which shows the UTC day, seconds and nanoseconds.
func rbDateInspect(class string, p rbDateParts, shown string) string {
	sec, ns := p.abs()
	u := rbDateAt(sec, ns, 0)
	return fmt.Sprintf("#<%s: %s ((%dj,%ds,%dn),%+ds,2299161j)>", class, shown, u.jd, u.df, u.sf, p.of)
}

// rbDateZones are the zone names DateTime reads besides numeric offsets (decision 133); MRI knows more.
var rbDateZones = map[string]int{
	"UTC": 0, "UT": 0, "GMT": 0, "Z": 0,
	"EST": -5 * 3600, "EDT": -4 * 3600, "CST": -6 * 3600, "CDT": -5 * 3600,
	"MST": -7 * 3600, "MDT": -6 * 3600, "PST": -8 * 3600, "PDT": -7 * 3600,
	"AKST": -9 * 3600, "AKDT": -8 * 3600, "HST": -10 * 3600,
	"BST": 3600, "CET": 3600, "CEST": 2 * 3600, "EET": 2 * 3600, "EEST": 3 * 3600,
	"IST": 5*3600 + 1800, "JST": 9 * 3600, "KST": 9 * 3600,
	"MSK": 3 * 3600, "WET": 0, "WEST": 3600, "BRT": -3 * 3600, "AST": -4 * 3600, "NST": -3*3600 - 1800,
	"ATLANTIC": -4 * 3600, "EASTERN": -5 * 3600, "CENTRAL": -6 * 3600, "MOUNTAIN": -7 * 3600, "PACIFIC": -8 * 3600, "ALASKAN": -9 * 3600, "HAWAIIAN": -10 * 3600,
	"AEST": 10 * 3600, "AEDT": 11 * 3600, "NZST": 12 * 3600, "NZDT": 13 * 3600,
}

var rbDateZoneRe = regexp.MustCompile(`^(?:(?:GMT|UTC))?([-+])(\d{1,2})(?::?(\d{2})(?::?(\d{2}))?)?$`)

var rbDateZoneFrac = regexp.MustCompile(`^(?:GMT|UTC)?([-+]\d{1,2})[.,](\d+)$`)

// rbDateZoneOffset reads a zone: a name from rbDateZones, or ±H, ±HH, ±HHMM, ±HH:MM[:SS], optionally after GMT/UTC.
func rbDateZoneOffset(s string) (int, bool) {
	s = strings.ToUpper(strings.TrimSpace(s))
	summer := 0
	if name, ok := strings.CutSuffix(s, " STANDARD TIME"); ok {
		s = name
	} else if name, ok := strings.CutSuffix(s, " DAYLIGHT TIME"); ok {
		s, summer = name, 3600
	} else if name, ok := strings.CutSuffix(s, " DST"); ok {
		s, summer = name, 3600
	}
	if off, ok := rbDateZones[s]; ok {
		return off + summer, true
	}
	if g := rbDateZoneFrac.FindStringSubmatch(s); g != nil { // +9.5
		h, _ := strconv.ParseFloat(g[1]+"."+g[2], 64)
		return int(math.Round(h * 3600)), true
	}
	if len(s) == 1 {
		if off, ok := rbTimeMilitaryZones[s[0]]; ok {
			return off, true
		}
	}
	g := rbDateZoneRe.FindStringSubmatch(s)
	if g == nil {
		return 0, false
	}
	off := rbAtoi(g[2])*3600 + rbAtoi(g[3])*60 + rbAtoi(g[4])
	if g[1] == "-" {
		off = -off
	}
	return off, true
}

// rbDateOffsetArg: a zone String or a fraction of a day; an unreadable or out-of-range offset is ignored (0), as MRI.
func rbDateOffsetArg(v any) int {
	var off int
	switch x := rbUnbox(v).(type) {
	case String:
		o, ok := rbDateZoneOffset(string(x))
		if !ok {
			return 0
		}
		off = o
	case nil:
		return 0
	default:
		r := rbDateRat(v, "Rational")
		r.Mul(r, big.NewRat(86400, 1))
		f, _ := r.Float64()
		off = int(math.Round(f))
	}
	if off < -86400 || off > 86400 {
		return 0
	}
	return off
}

// rbDateNow is the current instant at the local offset.
func rbDateNow() rbDateParts {
	return rbDateFromGoTime(time.Now())
}

var rbDateISO = regexp.MustCompile(`^\s*(-?\d{4,})-?(\d{2})-?(\d{2})`)

var rbDateOrdinal = regexp.MustCompile(`^\s*(\d{4})(-?)(\d{3})`)
var rbDateWeek = regexp.MustCompile(`(?i)^\s*(\d{4})-?w(\d{2})(-?\d)?`)
var rbDateISOTime = regexp.MustCompile(`^T\d{2}:?\d{2}`)
var rbDateMonth = regexp.MustCompile(`^\s*(\d{4}-\d{2})\s*$`)

func rbMonthByName(s string) int {
	s = strings.ToLower(s)
	for m := time.January; m <= time.December; m++ {
		name := strings.ToLower(m.String())
		if len(s) >= 3 && strings.HasPrefix(name, s) {
			return int(m)
		}
	}
	return 0
}

// rbDateByDay reads ISO 8601's other two dates at the start of s, the day of a year (2024-061) and of a week (2024-W10-3,
// with no day its Monday): the date, the bytes read, and whether a week's day was missing. A time may follow.
func rbDateByDay(s string) (t time.Time, n int, noDay, ok bool) {
	ends := func(n int) bool {
		if n == len(s) || rbDateISOTime.MatchString(s[n:]) {
			return true
		}
		c := s[n]
		return c != '_' && (c < '0' || c > '9') && (c|32 < 'a' || c|32 > 'z')
	}
	if g := rbDateOrdinal.FindStringSubmatch(s); g != nil {
		y, n := rbAtoi(g[1]), len(g[0])
		t = time.Date(y, 1, rbAtoi(g[3]), 0, 0, 0, 0, time.UTC)
		return t, n, false, t.Year() == y && ends(n)
	}
	g := rbDateWeek.FindStringSubmatch(s)
	if g == nil {
		return t, 0, false, false
	}
	y, w, n, day := rbAtoi(g[1]), rbAtoi(g[2]), len(g[0]), g[3]
	if !ends(n) && day != "" {
		n, day = n-len(day), ""
	}
	t = time.Date(y, 1, 4, 0, 0, 0, 0, time.UTC) // always in week 1
	t = t.AddDate(0, 0, (w-1)*7-(int(t.Weekday())+6)%7)
	if ty, tw := t.ISOWeek(); ty != y || tw != w || !ends(n) {
		return t, 0, false, false
	}
	if day == "" {
		return t, n, true, true
	}
	d := rbAtoi(strings.TrimPrefix(day, "-"))
	return t.AddDate(0, 0, d-1), n, false, d >= 1 && d <= 7
}

// rbDateISO8601 is Date.iso8601: parse's dates, but a month may lack its day and a week may not.
func rbDateISO8601(s string) rbDateParts {
	if g := rbDateMonth.FindStringSubmatch(s); g != nil {
		s = g[1] + "-01"
	}
	if g := rbDateISO.FindStringSubmatch(s); g != nil {
		return rbDateCivil(rbAtoi(g[1]), rbAtoi(g[2]), rbAtoi(g[3]))
	}
	t, _, noDay, ok := rbDateByDay(s)
	if noDay || !ok {
		panic(rbDateInvalid())
	}
	return rbDateCivil(t.Year(), int(t.Month()), t.Day())
}

// rbDateFracNs is a run of fraction digits as nanoseconds.
func rbDateFracNs(digits string) int {
	if digits == "" {
		return 0
	}
	digits = (digits + "000000000")[:9]
	n, _ := strconv.Atoi(digits)
	return n
}

// rbDateTimeMatch builds parts from a regexp's groups: year, month, day, hour, minute, second, fraction, zone.
func rbDateTimeMatch(re *regexp.Regexp, s string) (rbDateParts, bool) {
	g := re.FindStringSubmatch(s)
	if g == nil {
		return rbDateParts{}, false
	}
	m := rbAtoi(g[2])
	if m == 0 {
		m = rbMonthByName(g[2])
	}
	of := 0
	if g[8] != "" {
		o, ok := rbDateZoneOffset(g[8])
		if !ok {
			return rbDateParts{}, false
		}
		of = o
	}
	return rbDateTimeOf(rbAtoi(g[1]), m, rbAtoi(g[3]), rbAtoi(g[4]), rbAtoi(g[5]), rbAtoi(g[6]), rbDateFracNs(g[7]), of), true
}

var (
	rbDateISOExt   = regexp.MustCompile(`^\s*([-+]?\d{4,})-(\d{2})-(\d{2})(?:T(\d{2}):(\d{2})(?::(\d{2})(?:[.,](\d+))?)?\s*(Z|[-+]\d{2}(?::?\d{2})?)?)?\s*$`)
	rbDateISOBasic = regexp.MustCompile(`^\s*([-+]?\d{4})(\d{2})(\d{2})(?:T(\d{2})(\d{2})(?:(\d{2})(?:[.,](\d+))?)?\s*(Z|[-+]\d{2}(?:\d{2})?)?)?\s*$`)
	rbDateRFC3339  = regexp.MustCompile(`^\s*(-?\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?([Zz]|[-+]\d{2}:\d{2})\s*$`)
	rbDateHTTP     = regexp.MustCompile(`^\s*[A-Za-z]{3},\s+(\d{2})\s+([A-Za-z]{3})\s+(\d{4})\s+(\d{2}):(\d{2}):(\d{2})()\s+(GMT)\s*$`)
	rbDateRFC2822  = regexp.MustCompile(`^\s*(?:[A-Za-z]{3},\s*)?(\d{1,2})\s+([A-Za-z]{3})\s+(\d{2,})\s+(\d{2}):(\d{2})(?::(\d{2}))?()\s+([-+]\d{4}|[A-Za-z]{1,4})\s*$`)
	rbDateJISTime  = regexp.MustCompile(`^\s*([MTSHR])?(\d{2})\.(\d{2})\.(\d{2})(?:T(\d{2}):(\d{2})(?::(\d{2})(?:[.,](\d+))?)?\s*(Z|[-+]\d{2}(?::?\d{2})?)?)?\s*$`)
)

// rbDateTimeISO8601 is DateTime.iso8601/xmlschema: extended or basic calendar dates, with an optional time and zone.
func rbDateTimeISO8601(s string) rbDateParts {
	for _, re := range []*regexp.Regexp{rbDateISOExt, rbDateISOBasic} {
		if p, ok := rbDateTimeMatch(re, s); ok {
			return p
		}
	}
	if t, n, noDay, ok := rbDateByDay(s); ok && !noDay {
		f, rest := &rbDateFrags{}, s[n:]
		f.clock(&rest)
		f.set(rbFJd, int(t.Unix()/86400)+rbJDEpoch)
		return rbDateTimeOfFrags(f)
	}
	panic(rbDateInvalid())
}

// rbDateTimeFormat parses s with one of the fixed-shape regexps (rbDateRFC3339, rbDateHTTP, rbDateRFC2822).
func rbDateTimeFormat(s string, re *regexp.Regexp) rbDateParts {
	g := re.FindStringSubmatch(s)
	if g == nil {
		panic(rbDateInvalid())
	}
	if re != rbDateRFC3339 {
		// day comes first in httpdate and rfc2822: reorder to y, m, d
		g[1], g[3] = g[3], g[1]
		if y, _ := strconv.Atoi(g[1]); len(g[1]) < 4 {
			switch {
			case y < 50:
				g[1] = strconv.Itoa(y + 2000)
			case y < 1000:
				g[1] = strconv.Itoa(y + 1900)
			}
		}
	}
	m := rbMonthByName(g[2])
	if m == 0 {
		m = rbAtoi(g[2])
	}
	of, ok := rbDateZoneOffset(g[8])
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateTimeOf(rbAtoi(g[1]), m, rbAtoi(g[3]), rbAtoi(g[4]), rbAtoi(g[5]), rbAtoi(g[6]), rbDateFracNs(g[7]), of)
}

// rbDateTimeJISX0301 is DateTime.jisx0301: an era date with an optional time, or ISO 8601.
func rbDateTimeJISX0301(s string) rbDateParts {
	g := rbDateJISTime.FindStringSubmatch(s)
	if g == nil {
		return rbDateTimeISO8601(s)
	}
	y, ok := rbJISEraYear(g[1], rbAtoi(g[2]))
	if !ok {
		panic(rbDateInvalid())
	}
	of := 0
	if g[9] != "" {
		of, _ = rbDateZoneOffset(g[9])
	}
	return rbDateTimeOf(y, rbAtoi(g[3]), rbAtoi(g[4]), rbAtoi(g[5]), rbAtoi(g[6]), rbAtoi(g[7]), rbDateFracNs(g[8]), of)
}

// rbEras are the JIS X 0301 Japanese era codes, most recent first, each with its first Gregorian day and the year it calls 1.
var rbEras = []struct {
	y, m, d  int
	code     byte
	yearBase int
}{
	{2019, 5, 1, 'R', 2019},
	{1989, 1, 8, 'H', 1989},
	{1926, 12, 25, 'S', 1926},
	{1912, 7, 30, 'T', 1912},
	{1873, 1, 1, 'M', 1868}, // Japan adopted the Gregorian calendar in Meiji 6; MRI's jisx0301 has no Meiji dates before it
}

// rbJISX0301 is jd's JIS X 0301 date, or plain ISO before the Meiji era (as MRI's).
func rbJISX0301(jd int) string {
	t := rbJDTime(jd)
	for _, e := range rbEras {
		if start, ok := rbCivilJD(e.y, e.m, e.d); ok && jd >= start {
			return fmt.Sprintf("%c%02d.%02d.%02d", e.code, t.Year()-e.yearBase+1, int(t.Month()), t.Day())
		}
	}
	return rbStrftime(t, "%Y-%m-%d", true, false)
}

var rbJISX0301Re = regexp.MustCompile(`^([MTSHR])?(\d{2})\.(\d{2})\.(\d{2})$`)

// rbJISEraYear is the Gregorian year of year n of era code; no code is Heisei, as MRI.
func rbJISEraYear(code string, n int) (int, bool) {
	c := byte('H')
	if code != "" {
		c = code[0]
	}
	for _, e := range rbEras {
		if e.code == c {
			return e.yearBase + n - 1, true
		}
	}
	return 0, false
}

// rbJISX0301Parse reads a JIS X 0301 date, or an ISO 8601 one.
func rbJISX0301Parse(s string) rbDateParts {
	g := rbJISX0301Re.FindStringSubmatch(s)
	if g == nil {
		return rbDateISO8601(s)
	}
	y, ok := rbJISEraYear(g[1], rbAtoi(g[2]))
	if !ok {
		panic(rbDateInvalid())
	}
	return rbDateCivil(y, rbAtoi(g[3]), rbAtoi(g[4]))
}

func (x *DateTime) rbSuccAny() any { return x.Succ_ofDateTime() }
