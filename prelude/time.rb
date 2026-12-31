# rbs_inline: enabled

# utc marks MRI's UTC mode, which prints "UTC" rather than "+0000".
# @go_type struct { t time.Time; utc bool }
class Time < Object
  include Comparable

  #: (?in: untyped) -> Time
  def self.now(in: nil) = %x{
    loc, utc := rbTimeZoneArg(in, time.Local)
    return &Time{t: time.Now().In(loc), utc: utc}
  }

  # The subsec argument counts unit (MRI's default :microsecond); the zone is the in: keyword, as MRI's.
  #: (Integer, ?untyped, ?Symbol, ?in: untyped) -> Time
  def self.at(sec, sub = 0, unit = :microsecond, in: nil) = %x{
    loc, utc := rbTimeZoneArg(in, time.Local)
    return &Time{t: time.Unix(int64(sec), 0).Add(rbTimeSubsec(sub, unit)).In(loc), utc: utc}
  }

  #: (Float, ?untyped, ?Symbol, ?in: untyped) -> Time
  def self.__at_float(sec, sub = 0, unit = :microsecond, in: nil) = %x{
    loc, utc := rbTimeZoneArg(in, time.Local)
    return &Time{t: rbTimeFromFloat(float64(sec)).Add(rbTimeSubsec(sub, unit)).In(loc), utc: utc}
  }

  #: (Rational, ?untyped, ?Symbol, ?in: untyped) -> Time
  def self.__at_rational(sec, sub = 0, unit = :microsecond, in: nil) = %x{
    loc, utc := rbTimeZoneArg(in, time.Local)
    return &Time{t: time.Unix(0, 0).Add(rbRatDur(&sec.v)).Add(rbTimeSubsec(sub, unit)).In(loc), utc: utc}
  }

  # Time.at of a value whose class is known only at run time (a number from JSON, decision 610).
  #: (untyped, ?untyped, ?Symbol, ?in: untyped) -> Time
  def self.__at_dyn(sec, sub = 0, unit = :microsecond, in: nil) = %x{
    t, utc := rbTimeAt(sec)
    if in != nil {
      loc, zoneUTC := rbTimeZoneArg(in, time.Local)
      t, utc = t.In(loc), zoneUTC
    }
    return &Time{t: t.Add(rbTimeSubsec(sub, unit)), utc: utc}
  }

  # Time.at(time): the same instant, in the in: zone or the argument's own.
  #: (Time, ?in: untyped) -> Time
  def self.__at_time(t, in: nil) = %x{
    if in == nil {
      return &Time{t: t.t, utc: t.utc}
    }
    loc, utc := rbTimeZoneArg(in, time.Local)
    return &Time{t: t.t.In(loc), utc: utc}
  }

  # usec: microseconds, an Integer, Float or Rational.
  #: (Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?untyped) -> Time
  def self.utc(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = %x{
    rbTimeArgs(y, mo, d, h, mi, s)
    return &Time{t: time.Date(int(y), time.Month(mo), int(d), int(h), int(mi), int(s), 0, time.UTC).Add(rbTimeSubsec(usec, "microsecond")), utc: true}
  }

  #: (Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?untyped) -> Time
  def self.gm(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = utc(y, mo, d, h, mi, s, usec)

  #: (Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?untyped) -> Time
  def self.local(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = %x{
    rbTimeArgs(y, mo, d, h, mi, s)
    return &Time{t: time.Date(int(y), time.Month(mo), int(d), int(h), int(mi), int(s), 0, time.Local).Add(rbTimeSubsec(usec, "microsecond"))}
  }

  #: (Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?untyped) -> Time
  def self.mktime(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = local(y, mo, d, h, mi, s, usec)

  # Numeric Strings, as MRI's utc and local take them (net-ftp's TIME_PARSER passes regexp captures, decision 416).
  # ponytail: no month names ("jan")
  #: (String, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped) -> Time
  def self.__utc_string(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0)
    utc(__time_int(y), __time_int(mo), __time_int(d), __time_int(h), __time_int(mi), __time_int(s), usec || 0)
  end

  #: (String, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped) -> Time
  def self.__local_string(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0)
    local(__time_int(y), __time_int(mo), __time_int(d), __time_int(h), __time_int(mi), __time_int(s), usec || 0)
  end

  #: (String, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped) -> Time
  def self.__gm_string(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = __utc_string(y, mo, d, h, mi, s, usec)

  #: (String, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped, ?untyped) -> Time
  def self.__mktime_string(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, usec = 0) = __local_string(y, mo, d, h, mi, s, usec)

  #: (untyped) -> Integer
  def self.__time_int(x) = x.is_a?(String) ? Integer(x, 10) : x

  #: (Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?Integer, ?untyped, ?in: untyped) -> Time
  def self.new(y, mo = 1, d = 1, h = 0, mi = 0, s = 0, zone = nil, in: nil) = %x{
    rbTimeArgs(y, mo, d, h, mi, s)
    if zone == nil {
      zone = in
    }
    loc, utc := rbTimeZoneArg(zone, time.Local)
    return &Time{t: time.Date(int(y), time.Month(mo), int(d), int(h), int(mi), int(s), 0, loc), utc: utc}
  }

  #: () -> Time
  def self.__new_0 = now

  # Time.new("2020-12-25 00:56:17.5 +09:00") (Ruby 3.3): a year alone, or a date with a full time, then an optional
  # zone ("Z", "UTC", a military letter, +HH:MM, +HHMM, +HH:MM:SS); without one, in: or local. Any other shape, and a part
  # out of its range, is MRI's ArgumentError.
  # precision truncates the fraction's digits (nil or negative keeps them: past 9 digits, Go's nanoseconds, are lost).
  #: (String, ?precision: Integer?, ?in: untyped) -> Time
  def self.__new_string(str, precision: 9, in: nil) = %x{
    return rbTimeParseNew(string(str), rbOptToPtr(precision), in)
  }

  #: () -> Integer
  def year = %x{ Integer(self.t.Year()) }

  #: () -> Integer
  def month = %x{ Integer(self.t.Month()) }

  #: () -> Integer
  def mon = month

  #: () -> Integer
  def day = %x{ Integer(self.t.Day()) }

  #: () -> Integer
  def mday = day

  #: () -> Integer
  def hour = %x{ Integer(self.t.Hour()) }

  #: () -> Integer
  def min = %x{ Integer(self.t.Minute()) }

  #: () -> Integer
  def sec = %x{ Integer(self.t.Second()) }

  #: () -> Integer
  def usec = %x{ Integer(self.t.Nanosecond() / 1000) }

  #: () -> Integer
  def nsec = %x{ Integer(self.t.Nanosecond()) }

  # The fraction of a second: a Rational, or Integer 0 on a whole second, as MRI's.
  #: () -> untyped
  def subsec
    return 0 if nsec.zero?

    Rational(nsec, 1_000_000_000)
  end

  #: () -> Integer
  def wday = %x{ Integer(self.t.Weekday()) }

  #: () -> Integer
  def yday = %x{ Integer(self.t.YearDay()) }

  #: () -> bool
  def sunday? = wday == 0

  #: () -> bool
  def monday? = wday == 1

  #: () -> bool
  def tuesday? = wday == 2

  #: () -> bool
  def wednesday? = wday == 3

  #: () -> bool
  def thursday? = wday == 4

  #: () -> bool
  def friday? = wday == 5

  #: () -> bool
  def saturday? = wday == 6

  #: () -> Integer
  def utc_offset = %x{
    _, off := self.t.Zone()
    return Integer(off)
  }

  #: () -> Integer
  def gmt_offset = utc_offset

  # nil for a fixed offset (in: "+09:00"), as MRI's.
  #: () -> String?
  def zone = %x{
    if self.utc {
      return Ref(String("UTC"))
    }
    name, _ := self.t.Zone()
    if name == "" {
      return nil
    }
    return Ref(String(name))
  }

  #: () -> bool
  def utc? = %x{ Boolean(self.utc) }

  # MRI converts the receiver in place.
  #: () -> Time
  def utc = %x{
    if self.utc {
      return self
    }
    self.rbFrozenGuard()
    self.t, self.utc = self.t.UTC(), true
    return self
  }

  #: () -> Time
  def gmtime = utc

  #: (?untyped) -> Time
  def localtime(off = nil) = %x{
    loc, utc := rbTimeZoneArg(off, time.Local)
    if utc && bool(self.utc) || !utc && !bool(self.utc) && loc == time.Local && self.t.Location() == time.Local {
      return self // there already: a frozen Time may ask, but not for the same offset by number, as in MRI
    }
    self.rbFrozenGuard()
    self.t, self.utc = self.t.In(loc), utc
    return self
  }

  # A copy, as utc and localtime change the receiver.
  #: () -> Time
  def dup = %x{ return &Time{t: self.t, utc: self.utc} }

  # What Kernel#clone copies with.
  #: () -> untyped
  def _dup = dup

  #: () -> Time
  def getutc = %x{ return &Time{t: self.t.UTC(), utc: true} }

  #: () -> Time
  def getgm = getutc

  #: () -> bool
  def gmt? = utc?

  #: () -> Integer
  def gmtoff = utc_offset

  #: (?untyped) -> Time
  def getlocal(off = nil) = %x{
    loc, utc := rbTimeZoneArg(off, time.Local)
    return &Time{t: self.t.In(loc), utc: utc}
  }

  #: () -> Integer
  def to_i = %x{ Integer(self.t.Unix()) }

  #: () -> Integer
  def tv_sec = to_i

  #: () -> Integer
  def tv_usec = usec

  #: () -> Integer
  def tv_nsec = nsec

  #: () -> Array[untyped]
  def to_a = [sec, min, hour, day, month, year, wday, yday, isdst, zone]

  #: () -> Float
  def to_f = %x{ Float(float64(self.t.UnixNano()) / 1e9) }

  # Seconds since the epoch, exactly: nanoseconds over a billion.
  #: () -> Rational
  def to_r = Rational(to_i * 1_000_000_000 + nsec, 1_000_000_000)

  #: () -> bool
  def dst? = %x{ Boolean(self.t.IsDST()) }

  # Pattern matching: nil is every key, else the known ones asked for (an unknown key is skipped, as MRI's).
  #: (Array[Symbol]?) -> Hash[Symbol, untyped]
  def deconstruct_keys(keys)
    all = { year: year, month: month, day: day, yday: yday, wday: wday, hour: hour, min: min, sec: sec,
            subsec: subsec, dst: dst?, zone: zone } #: Hash[Symbol, untyped]
    keys.nil? ? all : all.slice(*keys)
  end

  #: () -> bool
  def isdst = dst?

  #: (?Integer) -> Time
  def round(digits = 0) = %x{ return &Time{t: rbTimeRound(self.t, int(digits), 0), utc: self.utc} }

  #: (?Integer) -> Time
  def floor(digits = 0) = %x{ return &Time{t: rbTimeRound(self.t, int(digits), -1), utc: self.utc} }

  #: (?Integer) -> Time
  def ceil(digits = 0) = %x{ return &Time{t: rbTimeRound(self.t, int(digits), 1), utc: self.utc} }

  #: () -> String
  def ctime = %x{ String(self.t.Format(time.ANSIC)) }

  #: () -> String
  def asctime = ctime

  #: (Integer) -> Time
  def +(secs) = %x{ return &Time{t: self.t.Add(time.Duration(secs) * time.Second), utc: self.utc} }

  #: (Float) -> Time
  def __plus_float(secs) = %x{ return &Time{t: self.t.Add(rbTimeFloatDur(float64(secs))), utc: self.utc} }

  #: (Integer) -> Time
  def -(secs) = %x{ return &Time{t: self.t.Add(-time.Duration(secs) * time.Second), utc: self.utc} }

  #: (Float) -> Time
  def __minus_float(secs) = %x{ return &Time{t: self.t.Add(rbTimeFloatDur(-float64(secs))), utc: self.utc} }

  #: (Rational) -> Time
  def __plus_rational(secs) = %x{ return &Time{t: self.t.Add(rbRatDur(&secs.v)), utc: self.utc} }

  #: (Rational) -> Time
  def __minus_rational(secs) = %x{ return &Time{t: self.t.Add(-rbRatDur(&secs.v)), utc: self.utc} }

  # A number of seconds whose class only the run knows (decision 610).
  #: (untyped) -> Time
  def __plus_dyn(secs) = %x{ return &Time{t: self.t.Add(rbTimeSecs(secs)), utc: self.utc} }

  #: (untyped) -> untyped
  def __minus_dyn(other) = %x{
    if t, ok := rbUnbox(other).(*Time); ok {
      return Float(self.t.Sub(t.t).Seconds())
    }
    return &Time{t: self.t.Add(-rbTimeSecs(other)), utc: self.utc}
  }

  #: (Time) -> Float
  def __minus_time(other) = %x{ Float(self.t.Sub(other.t).Seconds()) }

  #: (Time) -> Integer
  def <=>(other) = %x{ Integer(self.t.Compare(other.t)) }

  #: (untyped) -> bool
  def ==(other) = %x{
    o, ok := other.(*Time)
    return Boolean(ok && self.t.Equal(o.t))
  }

  #: (untyped) -> bool
  def eql?(other) = self == other

  #: () -> Integer
  def hash = %x{ Integer(self.t.UnixNano()) }

  #: (String) -> String
  def strftime(fmt) = %x{ String(rbStrftime(self.t, string(fmt), self.utc, true)) }

  #: () -> String
  def to_s = %x{ String(rbTimeToS(self.t, self.utc)) }

  #: () -> String
  def inspect = %x{ String(rbTimeInspect(self.t, self.utc)) }

  #: (?Integer) -> String
  def iso8601(digits = 0) = %x{
    s := rbStrftime(self.t, "%Y-%m-%dT%H:%M:%S", self.utc, false)
    if digits > 0 {
      s += "." + rbStrftime(self.t, "%"+strconv.Itoa(int(digits))+"N", self.utc, false)
    }
    if self.utc {
      return String(s + "Z")
    }
    return String(s + rbStrftime(self.t, "%:z", self.utc, false))
  }

  #: (?Integer) -> String
  def xmlschema(digits = 0) = iso8601(digits)

  #: () -> String
  def httpdate = %x{ String(self.t.UTC().Format("Mon, 02 Jan 2006 15:04:05 GMT")) }

  # UTC mode prints -0000, as MRI's.
  #: () -> String
  def rfc2822 = %x{
    if self.utc {
      return String(self.t.Format("Mon, 02 Jan 2006 15:04:05 -0000"))
    }
    return String(self.t.Format("Mon, 02 Jan 2006 15:04:05 -0700"))
  }

  #: () -> String
  def rfc822 = rfc2822
end
