//go:build rugaroo_prelude

// Package prelude is concatenated verbatim into the output (loadPreludeGo). `go vet -tags rugaroo_prelude ./prelude/go` type-checks it against generated stubs for the types generated code declares (0_stubs.go, decision 154).
package prelude

import (
	"bytes"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

func rbTimeArgs(y, mo, d, h, mi, s Integer) {
	var msg string
	switch {
	case mo < 1 || mo > 12:
		msg = "mon out of range"
	case d == 0:
		msg = "mday out of range"
	case d < 0 || d > 31 || h < 0 || mi < 0 || s < 0 || s >= 64: // MRI's messages differ by which check caught the value
		msg = "argument out of range"
	case h > 24:
		msg = "hour out of range"
	case mi > 59 || h == 24 && mi > 0:
		msg = "min out of range"
	case s > 60:
		msg = "sec out of range"
	default:
		return
	}
	panic(NewArgumentError(Ref(String(msg))))
}

func rbTimeFromFloat(f float64) time.Time {
	return time.Unix(0, 0).Add(rbTimeFloatDur(f))
}

// rbTimeFloatDur is f seconds exactly, floored to a nanosecond, as MRI's Time keeps the Float's exact value (-1.3 is 98.6999999999 past 100).
func rbTimeFloatDur(f float64) time.Duration {
	switch {
	case math.IsNaN(f):
		panic(NewFloatDomainError(Ref(String("NaN"))))
	case math.IsInf(f, 1):
		panic(NewFloatDomainError(Ref(String("Infinity"))))
	case math.IsInf(f, -1):
		panic(NewFloatDomainError(Ref(String("-Infinity"))))
	}
	r := new(big.Rat).SetFloat64(f)
	r.Mul(r, big.NewRat(1e9, 1))
	return time.Duration(new(big.Int).Div(r.Num(), r.Denom()).Int64())
}

// rbTimeZoneArg resolves nil/Integer-offset/zone-String/`in:`-Hash (decision 23 has no real keyword params) to a Location and MRI's UTC flag (decision 39).
// ponytail: no TypeError for a wrong argument class (e.g. Time.at's unsupported subsec arg); only unrecognised zone strings/out-of-range offsets raise.
func rbTimeZoneArg(zone any, def *time.Location) (*time.Location, bool) {
	switch v := rbUnbox(zone).(type) {
	case String:
		return rbTimeZoneLocation(rbTimeZoneOffset(string(v)))
	case Integer:
		return rbTimeZoneLocation(rbTimeZoneOffsetInt(int(v)))
	case *Hash[Symbol, String]:
		if z, ok := v.rbGet(Symbol("in")); ok {
			return rbTimeZoneLocation(rbTimeZoneOffset(string(z)))
		}
	case *Hash[Symbol, Integer]:
		if z, ok := v.rbGet(Symbol("in")); ok {
			return rbTimeZoneLocation(rbTimeZoneOffsetInt(int(z)))
		}
	case *Hash[Symbol, any]:
		if z, ok := v.rbGet(Symbol("in")); ok {
			return rbTimeZoneArg(rbUnbox(z), def)
		}
	}
	return def, false
}

// rbTimeSubsec is Time.at's subsec argument in unit, as a Duration (Go keeps nanoseconds; finer fractions truncate).
// rbRatDur is r seconds as a Duration, floored to the nanosecond as MRI's Time keeps them.
func rbRatDur(r *big.Rat) time.Duration {
	n := new(big.Rat).Mul(r, new(big.Rat).SetInt64(1e9))
	return time.Duration(new(big.Int).Div(n.Num(), n.Denom()).Int64())
}

// rbTimeSecs is a number of seconds of any class as a duration.
func rbTimeSecs(secs any) time.Duration {
	switch v := rbUnbox(secs).(type) {
	case Integer:
		return time.Duration(v) * time.Second
	case Float:
		return rbTimeFloatDur(float64(v))
	case *Rational:
		return rbRatDur(&v.v)
	}
	panic(NewTypeError(Ref(String("can't convert " + rbClassName(secs) + " into an exact number"))))
}

// rbTimeAt is Time.at's instant for a value of any class: a number of seconds, or another Time in its own zone.
func rbTimeAt(sec any) (t time.Time, utc bool) {
	switch v := rbUnbox(sec).(type) {
	case Integer:
		return time.Unix(int64(v), 0), false
	case Float:
		return rbTimeFromFloat(float64(v)), false
	case *Rational:
		return time.Unix(0, 0).Add(rbRatDur(&v.v)), false
	case *Time:
		return v.t, v.utc
	}
	panic(NewTypeError(Ref(String("can't convert " + rbClassName(sec) + " into an exact number"))))
}

func rbTimeSubsec(sub any, unit Symbol) time.Duration {
	var scale int64
	switch unit {
	case "millisecond":
		scale = 1e6
	case "microsecond", "usec":
		scale = 1e3
	case "nanosecond", "nsec":
		scale = 1
	default:
		panic(NewArgumentError(Ref(String("unexpected unit: " + string(unit)))))
	}
	r := new(big.Rat)
	switch v := rbUnbox(sub).(type) {
	case Integer:
		return time.Duration(int64(v) * scale)
	case Float:
		r.SetFloat64(float64(v))
	case *Rational:
		r.Set(&v.v)
	default:
		panic(NewTypeError(Ref(String("can't convert " + rbClassName(sub) + " into an exact number"))))
	}
	r.Mul(r, new(big.Rat).SetInt64(scale))
	q := new(big.Int).Div(r.Num(), r.Denom()) // Euclidean: floors, as the denominator is positive
	return time.Duration(q.Int64())
}

func rbTimeZoneLocation(off int, isUTC bool) (*time.Location, bool) {
	if isUTC {
		return time.UTC, true
	}
	return time.FixedZone("", off), false
}

func rbTimeZoneOffsetInt(n int) (off int, isUTC bool) {
	if n <= -86400 || n >= 86400 {
		panic(NewArgumentError(Ref(String("utc_offset out of range"))))
	}
	return n, false
}

// rbTimeMilitaryZones maps MRI's single-letter zones (A-I,K-Y; J is unused, Z is handled as UTC alongside the word "UTC").
var rbTimeMilitaryZones = map[byte]int{
	'A': 3600, 'B': 7200, 'C': 10800, 'D': 14400, 'E': 18000, 'F': 21600,
	'G': 25200, 'H': 28800, 'I': 32400, 'K': 36000, 'L': 39600, 'M': 43200,
	'N': -3600, 'O': -7200, 'P': -10800, 'Q': -14400, 'R': -18000, 'S': -21600,
	'T': -25200, 'U': -28800, 'V': -32400, 'W': -36000, 'X': -39600, 'Y': -43200,
}

// rbTimeZoneOffset parses a zone String as MRI's Time.new/localtime do.
func rbTimeZoneOffset(zone string) (off int, isUTC bool) {
	if strings.EqualFold(zone, "UTC") || zone == "Z" {
		return 0, true
	}
	if len(zone) == 1 {
		if off, ok := rbTimeMilitaryZones[zone[0]]; ok {
			return off, false
		}
		panic(rbTimeZoneFormatError(zone))
	}
	if zone[0] != '+' && zone[0] != '-' {
		panic(rbTimeZoneFormatError(zone))
	}
	hh, mm, ss, ok := rbTimeZoneDigits(zone[1:])
	if !ok {
		panic(rbTimeZoneFormatError(zone))
	}
	total := hh*3600 + mm*60 + ss
	if zone[0] == '-' && total == 0 {
		return 0, true // "-00:00"/"-0000": MRI treats a negative zero offset as UTC.
	}
	if zone[0] == '-' {
		total = -total
	}
	return rbTimeZoneOffsetInt(total)
}

// rbTimeZoneDigits reads HH, HH:MM, HH:MM:SS, HHMM or HHMMSS after the sign.
func rbTimeZoneDigits(s string) (hh, mm, ss int, ok bool) {
	d2 := func(s string, max int) (int, bool) {
		if len(s) != 2 || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
			return 0, false
		}
		v := int(s[0]-'0')*10 + int(s[1]-'0')
		return v, v <= max
	}
	switch len(s) {
	case 2:
		h, hok := d2(s, 99)
		return h, 0, 0, hok
	case 4:
		h, hok := d2(s[0:2], 99)
		m, mok := d2(s[2:4], 59)
		return h, m, 0, hok && mok
	case 5:
		if s[2] != ':' {
			return 0, 0, 0, false
		}
		h, hok := d2(s[0:2], 99)
		m, mok := d2(s[3:5], 59)
		return h, m, 0, hok && mok
	case 6:
		h, hok := d2(s[0:2], 99)
		m, mok := d2(s[2:4], 59)
		sec, sok := d2(s[4:6], 59)
		return h, m, sec, hok && mok && sok
	case 8:
		if s[2] != ':' || s[5] != ':' {
			return 0, 0, 0, false
		}
		h, hok := d2(s[0:2], 99)
		m, mok := d2(s[3:5], 59)
		sec, sok := d2(s[6:8], 59)
		return h, m, sec, hok && mok && sok
	}
	return 0, 0, 0, false
}

func rbTimeZoneFormatError(zone string) any {
	return NewArgumentError(Ref(String(`"+HH:MM", "-HH:MM", "UTC" or "A".."I","K".."Z" expected for utc_offset: ` + zone)))
}

// rbTimeRound rounds/floors/ceils (mode -1/0/1) t's fractional second to `digits` decimal places, ties toward +infinity as MRI's Time#round does (unlike Float#round's ties-away-from-zero).
func rbTimeRound(t time.Time, digits, mode int) time.Time {
	if digits < 0 {
		panic(NewArgumentError(Ref(String("negative ndigits given"))))
	}
	if digits > 9 {
		digits = 9
	}
	unit := int64(1)
	for range 9 - digits {
		unit *= 10
	}
	nsec := int64(t.Nanosecond())
	var rounded int64
	switch {
	case mode < 0:
		rounded = (nsec / unit) * unit
	case mode > 0:
		rounded = ((nsec + unit - 1) / unit) * unit
	default:
		rounded = ((nsec + unit/2) / unit) * unit
	}
	sec := t.Unix()
	if rounded >= 1_000_000_000 {
		sec++
		rounded = 0
	}
	return time.Unix(sec, rounded).In(t.Location())
}

// rbTimeToS is Time#to_s: MRI prints UTC as "UTC" and any other zone as its offset.
func rbTimeToS(t time.Time, utc bool) string {
	if utc {
		return rbStrftime(t, "%Y-%m-%d %H:%M:%S UTC", utc, false)
	}
	return rbStrftime(t, "%Y-%m-%d %H:%M:%S %z", utc, false)
}

func rbTimeInspect(t time.Time, utc bool) string {
	s := rbStrftime(t, "%Y-%m-%d %H:%M:%S", utc, false)
	if ns := t.Nanosecond(); ns != 0 {
		s += "." + strings.TrimRight(fmt.Sprintf("%09d", ns), "0")
	}
	if utc {
		return s + " UTC"
	}
	return s + " " + rbStrftime(t, "%z", utc, false)
}

// rbStrftimeMax is the longest result MRI's strftime builds before raising Errno::ERANGE (measured: "%3932160N" passes, one byte more fails).
const rbStrftimeMax = 3932160

// rbStrftime is MRI's strftime: flags - 0 _ ^ #, a width, and : for %z. strict is Time's: a directive missing
// its conversion (`%5`, a trailing `%`) is an ArgumentError; Date prints it as is. %+ is Date's only (rbDateStrftime
// expands it); Time prints it as is, as MRI's does.
func rbStrftime(t time.Time, format string, utc, strict bool) string {
	var b strings.Builder
	for i := 0; i < len(format); i++ {
		c := format[i]
		if c != '%' || i+1 >= len(format) {
			if c == '%' && strict {
				panic(NewArgumentError(Ref(String("invalid format: " + format))))
			}
			b.WriteByte(c)
			continue
		}
		start := i
		i++
		var flags []byte
		for i < len(format) && strings.IndexByte("-0_^#:", format[i]) >= 0 {
			flags = append(flags, format[i])
			i++
		}
		width := -1
		for i < len(format) && format[i] >= '0' && format[i] <= '9' {
			if width < 0 {
				width = 0
			}
			if width <= math.MaxInt32 {
				width = width*10 + int(format[i]-'0')
			}
			i++
		}
		if i+1 < len(format) && (format[i] == 'E' || format[i] == 'O') {
			i++ // the E and O modifiers (%Ey, %OS) change nothing here, as in MRI's C locale
		}
		if i >= len(format) {
			if strict && !bytes.ContainsAny(flags, ":") {
				panic(NewArgumentError(Ref(String("invalid format: " + format))))
			}
			b.WriteString(format[start:])
			break
		}
		if width > math.MaxInt32 { // MRI's width is an int: a wider one is not a directive, so it prints as is
			b.WriteString(format[start : i+1])
			continue
		}
		if b.Len()+max(width, 0) > rbStrftimeMax {
			msg := "Numerical result out of range"
			if runtime.GOOS == "darwin" {
				msg = "Result too large"
			}
			panic(NewErrno_ERANGE(Ref(String(msg + " - " + format))))
		}
		has := func(f byte) bool { return bytes.IndexByte(flags, f) >= 0 }
		num := func(v, w int, pad byte) string {
			if width >= 0 {
				w = width
			}
			switch {
			case has('-'):
				w = 0
			case has('_'):
				pad = ' '
			case has('0'):
				pad = '0'
			}
			s := strconv.Itoa(v)
			neg := v < 0
			if neg {
				s = s[1:]
				w--
			}
			if len(s) < w {
				s = strings.Repeat(string(pad), w-len(s)) + s
			}
			if neg {
				s = "-" + s
			}
			return s
		}
		text := func(s string) string {
			if has('^') {
				s = strings.ToUpper(s)
			}
			if has('#') {
				if strings.ToUpper(s) == s {
					s = strings.ToLower(s)
				} else {
					s = strings.ToUpper(s)
				}
			}
			pad := " "
			if has('0') {
				pad = "0"
			}
			if width > len(s) && !has('-') {
				s = strings.Repeat(pad, width-len(s)) + s
			}
			return s
		}
		hour12 := t.Hour() % 12
		if hour12 == 0 {
			hour12 = 12
		}
		if has(':') && format[i] != 'z' {
			b.WriteString(format[start : i+1])
			continue
		}
		switch format[i] {
		case 'Y':
			w := 0
			if t.Year() < 0 {
				w = 5
			} else if t.Year() < 1000 {
				w = 4
			}
			b.WriteString(num(t.Year(), w, '0'))
		case 'C':
			c := t.Year() / 100
			if t.Year() < 0 && t.Year()%100 != 0 {
				c-- // floor, as MRI's: year -5 is century -1
			}
			b.WriteString(num(c, 2, '0'))
		case 'y':
			b.WriteString(num(((t.Year()%100)+100)%100, 2, '0'))
		case 'm':
			b.WriteString(num(int(t.Month()), 2, '0'))
		case 'd':
			b.WriteString(num(t.Day(), 2, '0'))
		case 'e':
			b.WriteString(num(t.Day(), 2, ' '))
		case 'j':
			b.WriteString(num(t.YearDay(), 3, '0'))
		case 'H':
			b.WriteString(num(t.Hour(), 2, '0'))
		case 'k':
			b.WriteString(num(t.Hour(), 2, ' '))
		case 'I':
			b.WriteString(num(hour12, 2, '0'))
		case 'l':
			b.WriteString(num(hour12, 2, ' '))
		case 'M':
			b.WriteString(num(t.Minute(), 2, '0'))
		case 'S':
			b.WriteString(num(t.Second(), 2, '0'))
		case 'L', 'N':
			digits := 3
			if format[i] == 'N' {
				digits = 9
			}
			if width > 0 {
				digits = width
			}
			s := fmt.Sprintf("%09d", t.Nanosecond())
			if len(s) < digits {
				s += strings.Repeat("0", digits-len(s))
			}
			b.WriteString(s[:digits])
		case 'z':
			_, off := t.Zone()
			sign := '+'
			if off < 0 {
				sign, off = '-', -off
			}
			switch bytes.Count(flags, []byte{':'}) {
			case 0:
				fmt.Fprintf(&b, "%c%02d%02d", sign, off/3600, off%3600/60)
			case 1:
				fmt.Fprintf(&b, "%c%02d:%02d", sign, off/3600, off%3600/60)
			case 2:
				fmt.Fprintf(&b, "%c%02d:%02d:%02d", sign, off/3600, off%3600/60, off%60)
			default: // %:::z: only the precision needed
				fmt.Fprintf(&b, "%c%02d", sign, off/3600)
				if off%3600 != 0 {
					fmt.Fprintf(&b, ":%02d", off%3600/60)
				}
				if off%60 != 0 {
					fmt.Fprintf(&b, ":%02d", off%60)
				}
			}
		case 'Z':
			name, _ := t.Zone()
			if utc {
				name = "UTC"
			}
			b.WriteString(text(name))
		case 'A':
			b.WriteString(text(t.Weekday().String()))
		case 'a':
			b.WriteString(text(t.Weekday().String()[:3]))
		case 'B':
			b.WriteString(text(t.Month().String()))
		case 'b', 'h':
			b.WriteString(text(t.Month().String()[:3]))
		case 'p':
			ampm := "AM"
			if t.Hour() >= 12 {
				ampm = "PM"
			}
			if has('#') {
				ampm = strings.ToLower(ampm)
				flags = nil
			}
			b.WriteString(text(ampm))
		case 'P':
			ampm := "am"
			if t.Hour() >= 12 {
				ampm = "pm"
			}
			b.WriteString(text(ampm))
		case 'u':
			wd := int(t.Weekday())
			if wd == 0 {
				wd = 7
			}
			b.WriteString(num(wd, 1, '0'))
		case 'w':
			b.WriteString(num(int(t.Weekday()), 1, '0'))
		case 'U':
			b.WriteString(num((t.YearDay()+6-int(t.Weekday()))/7, 2, '0'))
		case 'W':
			b.WriteString(num((t.YearDay()+6-(int(t.Weekday())+6)%7)/7, 2, '0'))
		case 'G':
			y, _ := t.ISOWeek()
			w := 4
			if y < 0 {
				w = 5 // as %Y: the sign is extra
			}
			b.WriteString(num(y, w, '0'))
		case 'g':
			y, _ := t.ISOWeek()
			b.WriteString(num(((y%100)+100)%100, 2, '0'))
		case 'V':
			_, w := t.ISOWeek()
			b.WriteString(num(w, 2, '0'))
		case 's':
			b.WriteString(num(int(t.Unix()), 1, '0'))
		case 'n':
			b.WriteString("\n")
		case 't':
			b.WriteString("\t")
		case '%':
			b.WriteString(text("%"))
		case 'F':
			b.WriteString(text(rbStrftime(t, "%Y-%m-%d", utc, false)))
		case 'T', 'X':
			b.WriteString(text(rbStrftime(t, "%H:%M:%S", utc, false)))
		case 'D', 'x':
			b.WriteString(text(rbStrftime(t, "%m/%d/%y", utc, false)))
		case 'R':
			b.WriteString(text(rbStrftime(t, "%H:%M", utc, false)))
		case 'r':
			b.WriteString(text(rbStrftime(t, "%I:%M:%S %p", utc, false)))
		case 'c':
			b.WriteString(text(rbStrftime(t, "%a %b %e %H:%M:%S %Y", utc, false)))
		case 'v':
			b.WriteString(text(rbStrftime(t, "%e-%^b-%4Y", utc, false)))
		default:
			b.WriteString(format[start : i+1])
		}
	}
	return b.String()
}

var (
	rbTimeISOLayouts     = []string{"2006-01-02T15:04:05.999999999Z07:00", "2006-01-02T15:04:05.999999999", "2006-01-02"}
	rbTimeRFC2822Layouts = []string{"Mon, 2 Jan 2006 15:04:05 -0700", "2 Jan 2006 15:04:05 -0700", "Mon, 2 Jan 2006 15:04:05 MST", "2 Jan 2006 15:04:05 MST"}
	// ponytail: Time.parse's shapes are a fixed list; Date._parse's free-form heuristics would replace it.
	rbTimeLayouts = slices.Concat(rbTimeISOLayouts, rbTimeRFC2822Layouts, []string{
		"2006-01-02 15:04:05.999999999 -0700", "2006-01-02 15:04:05.999999999 -07:00", "2006-01-02 15:04:05.999999999 MST",
		"2006-01-02 15:04:05.999999999", "2006-01-02 15:04", "2006/01/02 15:04:05", "2006/01/02",
		time.ANSIC, time.UnixDate, "Jan 2 2006 15:04:05", "Jan 2 2006", "January 2, 2006", "2 January 2006",
	})
)

// rbTimeParseOr parses s with the first layout that fits, in local time
// unless s carries a zone; a Z, UTC or GMT zone is MRI's UTC mode.
func rbTimeParseOr(s string, layouts []string, msg string) *Time {
	for _, l := range layouts {
		if t, err := time.ParseInLocation(l, strings.TrimSpace(s), time.Local); err == nil {
			if name, off := t.Zone(); off == 0 && (name == "UTC" || name == "GMT") && t.Location() != time.Local {
				return &Time{t: t.UTC(), utc: true}
			}
			return &Time{t: t}
		}
	}
	panic(NewArgumentError(Ref(String(msg))))
}

// rbTimeStrptime is Time.strptime over Date's strptime (rbStrptimeFrags, every MRI directive): local time unless the format
// read a zone, UTC mode for Z/UTC/GMT, a fixed offset otherwise; an epoch is local time too. What is larger than the
// largest field given is now's.
func rbTimeStrptime(s, format string) *Time {
	f, ok := rbStrptimeFrags(s, format)
	if !ok {
		panic(NewArgumentError(Ref(String("invalid date or strptime format - '" + s + "' '" + format + "'"))))
	}
	if f.has[rbFSeconds] {
		return &Time{t: time.Unix(int64(f.v[rbFSeconds]), int64(f.v[rbFNs]))}
	}
	loc, utc := time.Local, false
	switch z := strings.ToUpper(f.zone); {
	case z == "":
	case z == "Z" || z == "UTC" || z == "GMT":
		loc, utc = time.UTC, true
	default:
		loc = time.FixedZone("", f.v[rbFOffset])
	}
	now := time.Now().In(loc)
	if f.has[rbFCwyear] || f.has[rbFCweek] || f.has[rbFCwday] || f.has[rbFWnum0] || f.has[rbFWnum1] || f.has[rbFYday] {
		f.fill(rbFYear, now.Year())
		if day := rbDateOfFrags(f); !f.all(rbFMon, rbFMday) {
			t := rbJDTime(day.jd)
			f.set(rbFYear, t.Year())
			f.set(rbFMon, int(t.Month()))
			f.set(rbFMday, t.Day())
		}
	}
	for _, d := range [][2]int{{rbFYear, now.Year()}, {rbFMon, int(now.Month())}, {rbFMday, now.Day()}, {rbFHour, now.Hour()}, {rbFMin, now.Minute()}} {
		if f.has[d[0]] {
			break
		}
		f.set(d[0], d[1])
	}
	f.fill(rbFMon, 1)
	f.fill(rbFMday, 1)
	return &Time{t: time.Date(f.v[rbFYear], time.Month(f.v[rbFMon]), f.v[rbFMday], f.v[rbFHour], f.v[rbFMin], f.v[rbFSec], f.v[rbFNs], loc), utc: utc}
}

// rbSystemLocal is Go's own Local, which loads lazily from $TZ: restored after ENV.delete("TZ") unset it, it reads the system zone, as MRI.
var rbSystemLocal = time.Local

// rbResetLocalZone rereads TZ on ENV["TZ"]=, as MRI's ruby_reset_timezone: a zoneinfo name, else a POSIX "NAME[+-]h[:mm[:ss]]" whose offset is west-positive; nil is the system zone, "" or anything unparsable UTC (named by its leading letters, as libc's tzset).
// ponytail: POSIX DST rules ("EST5EDT,M3.2.0,M11.1.0") are dropped, so such a zone stays on standard time; parse the rule when a program needs it.
// ponytail: time.Local is written unsynchronized; a thread reading local time while another assigns TZ races, as libc's tzset does.
func rbResetLocalZone(tz *String) {
	if tz == nil {
		time.Local = rbSystemLocal
		return
	}
	s := strings.TrimPrefix(string(*tz), ":")
	if s != "" && s != "Local" {
		if loc, err := time.LoadLocation(s); err == nil {
			time.Local = loc
			return
		}
	}
	i := 0
	for i < len(s) && (s[i] >= 'A' && s[i] <= 'Z' || s[i] >= 'a' && s[i] <= 'z') {
		i++
	}
	name, off := s[:i], 0
	if i < 3 {
		name, i = "UTC", len(s)
	}
	if rest := s[i:]; rest != "" {
		sign := 1
		switch rest[0] {
		case '-':
			sign, rest = -1, rest[1:]
		case '+':
			rest = rest[1:]
		}
		if f := strings.IndexAny(rest, ",ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz<"); f >= 0 {
			rest = rest[:f]
		}
		for k, unit := range []int{3600, 60, 1} {
			p, more, _ := strings.Cut(rest, ":")
			n, err := strconv.Atoi(p)
			if err != nil {
				if k == 0 && runtime.GOOS != "linux" { // glibc keeps the letters it read, at offset 0
					name = "UTC"
				}
				break
			}
			off += n * unit
			if rest = more; rest == "" {
				break
			}
		}
		off = -sign * off
	}
	time.Local = time.FixedZone(name, off)
}

var rbTimeNewRe = regexp.MustCompile(`^(\d{4,})(?:-(\d{2})-(\d{2})(?:[ T](\d{2}):(\d{2}):(\d{2})(?:\.(\d+))?)?)?\s*(Z|[+-]\d{2}(?::?\d{2}(?::?\d{2})?)?)?$`)

func rbTimeParseNew(s string, precision *Integer, in any) *Time {
	m := rbTimeNewRe.FindStringSubmatch(s)
	if m == nil || (m[2] != "" && m[4] == "") {
		panic(NewArgumentError(Ref(String("can't parse: " + strconv.Quote(s)))))
	}
	num := func(x string, def int) int {
		if x == "" {
			return def
		}
		v, _ := strconv.Atoi(x)
		return v
	}
	ns := 0
	if frac := m[7]; frac != "" {
		if precision != nil && *precision >= 0 && int(*precision) < len(frac) {
			frac = frac[:*precision]
		}
		frac = (frac + "000000000")[:9]
		ns = num(frac, 0)
	}
	loc, utc := rbTimeZoneArg(in, time.Local)
	switch z := m[8]; {
	case z == "Z":
		loc, utc = time.UTC, true
	case z != "":
		digits := strings.ReplaceAll(z[1:], ":", "")
		off := num(digits[0:2], 0)*3600 + num(digits[2:min(4, len(digits))], 0)*60
		if len(digits) > 4 {
			off += num(digits[4:], 0)
		}
		if z[0] == '-' {
			off = -off
		}
		loc, utc = time.FixedZone("", off), false
	}
	t := time.Date(num(m[1], 0), time.Month(num(m[2], 1)), num(m[3], 1), num(m[4], 0), num(m[5], 0), num(m[6], 0), ns, loc)
	return &Time{t: t, utc: utc}
}
