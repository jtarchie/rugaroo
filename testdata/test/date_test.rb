# rbs_inline: enabled

require "minitest/autorun"
require "date"
require "time"

# DateTime (decision 133); expected values are MRI's.
module DateTests
  class DateTimeTest < Minitest::Test
    def dt = DateTime.new(2024, 2, 29, 13, 45, 30, "+09:00")

    def test_readers
      d = dt
      assert_equal "2024-02-29T13:45:30+09:00", d.to_s
      assert_equal "#<DateTime: 2024-02-29T13:45:30+09:00 ((2460370j,17130s,0n),+32400s,2299161j)>", d.inspect
      assert_equal [13, 45, 45, 30, 30], [d.hour, d.minute, d.min, d.second, d.sec]
      assert_equal "+09:00", d.zone
      assert_equal Rational(3, 8), d.offset
      assert_equal Rational(1651, 2880), d.day_fraction
      assert_equal Rational(0, 1), d.sec_fraction
      assert_equal [2024, 2, 29, 4, 60, 2_460_370, 60_369], [d.year, d.month, d.day, d.wday, d.yday, d.jd, d.mjd]
      assert_equal [4, 9, 2024, true, true], [d.cwday, d.cweek, d.cwyear, d.leap?, d.thursday?]
      assert_equal true, d.is_a?(Date)
      assert_equal "DateTime", d.class.to_s
    end

    def test_new_forms
      assert_equal "-4712-01-01T00:00:00+00:00", DateTime.new.to_s
      assert_equal "2024-01-01T00:00:00+00:00", DateTime.civil(2024).to_s
      assert_equal "2024-01-01T23:59:59+00:00", DateTime.new(2024, 1, 1, -1, -1, -1).to_s
      assert_equal "2024-01-02T00:00:00+00:00", DateTime.new(2024, 1, 1, 24).to_s
      midnight = DateTime.new(2024, 1, 30, 24)
      assert_equal [31, 0, 2_460_341], [midnight.day, midnight.hour, midnight.jd]
      assert_equal "2024-02-29T00:00:00+00:00", (midnight >> 1).to_s
      assert_equal "#<DateTime: 2024-01-01T10:00:01+01:00 ((2460311j,32401s,500000000n),+3600s,2299161j)>", DateTime.new(2024, 1, 1, 10, 0, Rational(3, 2), Rational(1, 24)).inspect
      assert_equal "#<DateTime: 2024-01-01T10:00:01-05:30 ((2460311j,55801s,250000000n),-19800s,2299161j)>", DateTime.new(2024, 1, 1, 10, 0, 1.25, "-05:30").inspect
      assert_equal "2024-02-29T00:00:00+00:00", DateTime.jd(2_460_370).to_s
      assert_equal "2024-02-29T12:30:00+00:00", DateTime.jd(2_460_370, 12, 30).to_s
      assert_raises(NoMethodError) { DateTime.today }
      [[2024, 1, 1, 25, 0, 0], [2024, 1, 1, 0, 0, 60], [2023, 2, 29, 0, 0, 0]].each do |a|
        assert_raises(Date::Error) { DateTime.new(a.fetch(0), a.fetch(1), a.fetch(2), a.fetch(3), a.fetch(4), a.fetch(5)) }
      end
    end

    def test_offsets
      zones = ["-00:00", "Z", "UTC", "EST", "jst", "GMT+3", "+0930", "+9", "+25:00", "bogus"]
      got = zones.map { |z| DateTime.new(2024, 1, 1, 0, 0, 0, z).zone }
      assert_equal ["+00:00", "+00:00", "+00:00", "-05:00", "+09:00", "+03:00", "+09:30", "+09:00", "+00:00", "+00:00"], got
      assert_equal(["+01:00", "-01:00", "-12:00", "+00:00"], %w[A N Y J].map { |z| DateTime.new(2024, 1, 1, 0, 0, 0, z).zone })
      assert_equal "+24:00", DateTime.new(2024, 1, 1, 0, 0, 0, 1).zone
      assert_equal "+12:00", DateTime.new(2024, 1, 1, 0, 0, 0, 0.5).zone
      assert_equal "#<DateTime: 2024-01-01T00:00:00+03:25 ((2460310j,74057s,0n),+12343s,2299161j)>", DateTime.new(2024, 1, 1, 0, 0, 0, Rational(1, 7)).inspect
      d = dt
      assert_equal "2024-02-29T09:45:30+05:00", d.new_offset("+05:00").to_s
      assert_equal "2024-02-29T04:45:30+00:00", d.new_offset.to_s
      assert_equal "2024-02-28T23:45:30-05:00", d.new_offset(Rational(-5, 24)).to_s
      assert_equal true, d == d.new_offset(0)
    end

    def test_arithmetic
      d = dt
      assert_equal "2024-03-01T13:45:30+09:00", (d + 1).to_s
      assert_equal "2024-02-27T13:45:30+09:00", d.prev_day(2).to_s
      assert_equal "2024-03-01T13:45:30+09:00", d.next_day.to_s
      assert_equal "2024-02-29T07:45:30+09:00", (d - 0.25).to_s
      assert_equal "2024-02-29T21:45:30+09:00", (d + Rational(1, 3)).to_s
      assert_equal "2024-02-29T01:45:30+09:00", (d - Rational(1, 2)).to_s
      assert_equal "2024-03-02T01:45:30+09:00", (d + 1.5).to_s
      assert_equal "DateTime", (d + 1).class.to_s
      assert_equal Rational(2309, 2880), DateTime.new(2024, 3, 1) - d
      assert_equal 0.8017, (DateTime.new(2024, 3, 1) - d).to_f.round(4)
      assert_equal Rational(1, 2), Date.new(2024, 3, 1) - DateTime.new(2024, 2, 29, 12)
    end

    def test_month_arithmetic
      d = dt
      assert_equal "2024-03-29T13:45:30+09:00", (d >> 1).to_s
      assert_equal "2024-01-29T13:45:30+09:00", (d << 1).to_s
      assert_equal "2025-02-28T13:45:30+09:00", d.next_month(12).to_s
      assert_equal "2025-02-28T13:45:30+09:00", d.next_year.to_s
      assert_equal "2023-02-28T13:45:30+09:00", d.prev_year.to_s
      assert_equal "2024-02-29T12:00:00+00:00", (DateTime.new(2024, 1, 31, 12) >> 1).to_s
    end

    def test_comparison
      d = dt
      assert_equal true, d == DateTime.new(2024, 2, 29, 4, 45, 30)
      assert_equal(-1, d <=> DateTime.new(2024, 2, 29, 4, 45, 31))
      assert_equal true, Date.new(2024, 2, 29) == DateTime.new(2024, 2, 29)
      assert_equal(-1, Date.new(2024, 2, 29) <=> d)
      assert_equal true, d.eql?(DateTime.new(2024, 2, 29, 4, 45, 30))
      assert_equal true, d.hash == DateTime.new(2024, 2, 29, 4, 45, 30).hash
      assert_equal true, Date.new(2024, 1, 1).eql?(DateTime.new(2024, 1, 1))
      assert_equal true, DateTime.new(2024, 1, 1, 12) === Date.new(2024, 1, 1)
      h = { DateTime.new(2024, 1, 1) => 1 } #: Hash[DateTime, Integer]
      assert_equal 1, h[DateTime.new(2024, 1, 1)]
      sorted = [DateTime.new(2024, 1, 2), DateTime.new(2024, 1, 1)].sort
      assert_equal ["2024-01-01T00:00:00+00:00", "2024-01-02T00:00:00+00:00"], sorted.map(&:to_s)
      assert_equal "2024-01-02T00:00:00+00:00", [DateTime.new(2024, 1, 2), DateTime.new(2024, 1, 1)].max.to_s
      assert_equal ["2024-01-01T00:00:00+00:00", "2024-01-02T00:00:00+00:00", "2024-01-03T00:00:00+00:00"], (DateTime.new(2024, 1, 1)..DateTime.new(2024, 1, 3)).map(&:to_s)
    end

    def test_formatters
      d = dt
      assert_equal "2024-02-29T13:45:30+09:00", d.iso8601
      assert_equal "2024-02-29T13:45:30.000+09:00", d.iso8601(3)
      assert_equal "2024-02-29T13:45:30+09:00", d.xmlschema
      assert_equal "2024-02-29T13:45:30.0000+09:00", d.xmlschema(4)
      assert_equal "2024-02-29T13:45:30.0+09:00", d.rfc3339(1)
      assert_equal "R06.02.29T13:45:30+09:00", d.jisx0301
      assert_equal "R06.02.29T13:45:30.00+09:00", d.jisx0301(2)
      assert_equal "Thu, 29 Feb 2024 04:45:30 GMT", d.httpdate
      assert_equal "Thu, 29 Feb 2024 13:45:30 +0900", d.rfc2822
      assert_equal "2024-01-01T00:00:00.50+00:00", DateTime.new(2024, 1, 1, 0, 0, 0.5).iso8601(2)
      assert_equal "Thu Feb 29 13:45:30 2024 | 1709181930 | 000 000000000 000 | 1709181930000 | +09:00 | +09:00 | +09:00:00 | pm PM 01  1 060 08 09 2024 09 4",
                   d.strftime("%c | %s | %L %N %3N | %Q | %Z | %:z | %::z | %P %p %I %l %j %U %W %G %V %u")
      assert_equal "Thu Feb 29 13:45:30 +09:00 2024 29-FEB-2024 02/29/24 13:45:30 01:45:30 PM 13:45 13:45:30 02/29/24 2024-02-29 %Q",
                   d.strftime("%+ %v %x %X %r %R %T %D %F %%Q")
      assert_equal "2024-02-29T13:45:30+09:00", d.strftime
      assert_equal "+05:30:00|+05:30|+05:30", DateTime.new(2024, 3, 5, 1, 2, 3, "+05:30").strftime("%::z|%:::z|%Z")
      assert_equal "+09", d.strftime("%:::z")
    end

    def test_date_typed_datetime
      x = DateTime.new(2024, 2, 29, 23, 30) #: Date
      assert_equal "2024-02-29T23:30:00+00:00", x.to_s
      assert_equal "2024-02-29T23:30:00+00:00", x.strftime
      assert_equal "2024-02-29T23:30:00+00:00", x.iso8601
      assert_equal "2024-03-01T23:30:00+00:00", (x + 1).to_s
      assert_equal "DateTime", (x >> 1).class.to_s
    end

    def test_parsers
      assert_equal "#<DateTime: 2024-03-01T10:00:00+00:00 ((2460371j,36000s,0n),+0s,2299161j)>", DateTime.parse("2024-03-01 10:00").inspect
      assert_equal 59, DateTime.parse("2012-11-08T15:43:60").sec
      assert_raises(ArgumentError) { DateTime.parse("2012-11-08T15:43:61") }
      assert_equal "2024-03-05T15:04:00+00:00", DateTime.parse("March 5, 2024 3:04pm").to_s
      assert_equal "2001-02-03T04:05:06+07:00", DateTime.parse("Sat, 03 Feb 2001 04:05:06 +0700").to_s
      assert_equal "#<DateTime: 2024-03-01T10:00:00-05:00 ((2460371j,54000s,123000000n),-18000s,2299161j)>", DateTime.parse("2024-03-01T10:00:00.123-05:00").inspect
      assert_equal "2024-03-01 00:00:00 UTC", DateTime.parse("2024-03-01T00:00:00Z").to_time.utc.to_s
      assert_equal "2024-03-01T00:00:00+00:00", DateTime.iso8601("2024-03-01").to_s
      assert_equal "2024-03-01T10:11:12+00:00", DateTime.iso8601("20240301T101112Z").to_s
      assert_equal "2024-03-01T09:00:00+00:00", DateTime.iso8601("2024-03-01T10:00:00+01:00").new_offset(0).to_s
      assert_equal "2024-03-01T10:00:00+01:00", DateTime.rfc3339("2024-03-01T10:00:00+01:00").to_s
      assert_equal "2024-02-29T04:45:30+00:00", DateTime.httpdate("Thu, 29 Feb 2024 04:45:30 GMT").to_s
      assert_equal "2024-02-29T13:45:30+09:00", DateTime.rfc2822("Thu, 29 Feb 2024 13:45:30 +0900").to_s
      assert_equal "2024-02-29T13:45:30+01:00", DateTime.rfc2822("Thu, 29 Feb 2024 13:45:30 A").to_s
      assert_equal "2024-02-29T13:45:30+09:00", DateTime.jisx0301("R06.02.29T13:45:30+09:00").to_s
      assert_equal "1994-02-28T13:45:30+00:00", DateTime.jisx0301("06.02.28T13:45:30").to_s
      assert_equal "1994-02-28", Date.jisx0301("06.02.28").to_s
      assert_equal "2024-02-29T13:45:30+09:00", DateTime.xmlschema("2024-02-29T13:45:30+09:00").to_s
      %w[nope 2024-03-01].each do |s|
        assert_raises(Date::Error) { DateTime.rfc3339(s) }
      end
      assert_raises(Date::Error) { DateTime.parse("nope") }
      assert_raises(Date::Error) { DateTime.iso8601("garbage") }
    end

    def test_strptime
      assert_equal "2024-03-01T10:11:12+00:00", DateTime.strptime("2024-03-01T10:11:12+00:00").to_s
      assert_equal "2024-03-01T10:11:12+09:00", DateTime.strptime("2024-03-01 10:11:12 +0900", "%Y-%m-%d %H:%M:%S %z").to_s
      assert_equal "2024-03-01T13:02:03+00:00", DateTime.strptime("03/01/24 01:02:03 PM", "%D %I:%M:%S %p").to_s
      assert_equal "2024-02-29T04:45:30+00:00", DateTime.strptime("1709181930", "%s").to_s
      assert_equal "1969-12-31T23:59:59+00:00", DateTime.strptime("-1", "%s").to_s
      assert_equal "1969-12-31T23:59:58+00:00", DateTime.strptime("-1500", "%Q").to_s
      assert_equal "2024-03-01T00:00:00+00:00", DateTime.strptime("2024-03-01 %T", "%F %%T").to_s
      assert_raises(Date::Error) { DateTime.strptime("2024-03-01T10:11:12") }
    end

    def test_conversions
      d = dt
      assert_equal true, d.to_datetime.equal?(d)
      assert_equal "#<Date: 2024-02-29 ((2460370j,0s,0n),+0s,2299161j)>", d.to_date.inspect
      assert_equal "Date", d.to_date.class.to_s
      assert_equal "2024-02-29 13:45:30 +0900", d.to_time.to_s
      assert_equal 32_400, d.to_time.utc_offset
      assert_equal "2024-01-01 00:00:00 +0000", DateTime.new(2024, 1, 1).to_time.to_s
      assert_equal "#<DateTime: 2024-01-01T00:00:00+00:00 ((2460311j,0s,0n),+0s,2299161j)>", Date.new(2024, 1, 1).to_datetime.inspect
      assert_equal "#<DateTime: 1970-01-01T00:00:01+00:00 ((2440588j,1s,500000000n),+0s,2299161j)>", Time.at(1.5).utc.to_datetime.inspect
      assert_equal "2024-01-01T10:00:00+09:00", Time.new(2024, 1, 1, 10, 0, 0, "+09:00").to_datetime.to_s
    end

    def test_now
      n = DateTime.now
      assert_equal "DateTime", n.class.to_s
      assert_equal true, n.offset == Rational(Time.now.utc_offset, 86_400)
      assert_equal true, (n - DateTime.now).abs < Rational(1, 86_400)
      assert_equal true, n.year >= 2024
    end

    # A Date carries a day fraction after fractional arithmetic, as MRI's.
    def test_date_fractions
      half = Date.new(2024, 1, 1) + 0.5
      assert_equal "#<Date: 2024-01-01 ((2460311j,43200s,0n),+0s,2299161j)>", half.inspect
      assert_equal "#<Date: 2024-01-01 ((2460311j,43200s,0n),+0s,2299161j)>", (Date.new(2024, 1, 1) + Rational(1, 2)).inspect
      assert_equal false, half == Date.new(2024, 1, 1)
      assert_equal "#<Date: 2024-01-02 ((2460312j,0s,0n),+0s,2299161j)>", (half + 0.5).inspect
      assert_equal Rational(1, 4), (Date.new(2024, 1, 1) + Rational(1, 4)).day_fraction
      assert_equal " 5-MAR-2024|+00:00|+0000|+00:00|1709596800000|1709596800", Date.new(2024, 3, 5).strftime("%v|%Z|%z|%:z|%Q|%s")
      assert_equal "Tue, 5 Mar 2024 00:00:00 +0000", Date.new(2024, 3, 5).rfc2822
      assert_equal "00000001704067200000|1704067200000|       1704067200000|%Q", Date.new(2024, 1, 1).strftime("%20Q|%-20Q|%_20Q|%%Q")
    end
  end

  # Every strftime directive, flag and width, against MRI (the oracle compares each operand); the port to Ruby (decision 158) keeps these.
  class StrftimeTest < Minitest::Test
    def test_time_directives
      t = Time.new(2024, 3, 5, 7, 8, 9, "+09:30") + 0.5
      u = Time.utc(-5, 1, 2, 23, 59, 59)
      cases = {
        "%Y" => ["2024", "-0005"], "%C" => ["20", "-1"], "%y" => %w[24 95], "%m" => %w[03 01], "%d" => %w[05 02],
        "%e" => [" 5", " 2"], "%j" => %w[065 002], "%H" => %w[07 23], "%k" => [" 7", "23"], "%I" => %w[07 11],
        "%l" => [" 7", "11"], "%M" => %w[08 59], "%S" => %w[09 59], "%L" => %w[500 000], "%N" => %w[500000000 000000000],
        "%3N" => %w[500 000], "%6N" => %w[500000 000000], "%12N" => %w[500000000000 000000000000], "%1N" => %w[5 0], "%0N" => %w[500000000 000000000],
        "%z" => ["+0930", "+0000"], "%:z" => ["+09:30", "+00:00"], "%::z" => ["+09:30:00", "+00:00:00"], "%:::z" => ["+09:30", "+00"],
        "%Z" => ["", "UTC"], "%A" => %w[Tuesday Monday], "%a" => %w[Tue Mon], "%B" => %w[March January], "%b" => %w[Mar Jan],
        "%h" => %w[Mar Jan], "%p" => %w[AM PM], "%P" => %w[am pm], "%u" => %w[2 1], "%w" => %w[2 1], "%U" => %w[09 01],
        "%W" => %w[10 01], "%G" => ["2024", "-0005"], "%g" => %w[24 95], "%V" => %w[10 01], "%s" => ["1709588289", "-62324812801"],
        "%n" => %W[\n \n], "%t" => %W[\t \t], "%%" => ["%", "%"], "%F" => ["2024-03-05", "-0005-01-02"], "%T" => ["07:08:09", "23:59:59"],
        "%X" => ["07:08:09", "23:59:59"], "%D" => ["03/05/24", "01/02/95"], "%x" => ["03/05/24", "01/02/95"], "%R" => ["07:08", "23:59"],
        "%r" => ["07:08:09 AM", "11:59:59 PM"], "%c" => ["Tue Mar  5 07:08:09 2024", "Mon Jan  2 23:59:59 -0005"],
        "%v" => [" 5-MAR-2024", " 2-JAN--005"], "%+" => ["%+", "%+"], "%-d" => %w[5 2], "%-m" => %w[3 1], "%_m" => [" 3", " 1"],
        "%_5d" => ["    5", "    2"], "%05d" => %w[00005 00002], "%^a" => %w[TUE MON], "%^B" => %w[MARCH JANUARY], "%#p" => %w[am pm],
        "%#B" => %w[MARCH JANUARY], "%10A" => ["   Tuesday", "    Monday"], "%-10A" => %w[Tuesday Monday], "%010Y" => ["0000002024", "-000000005"],
        "%^10b" => ["       MAR", "       JAN"], "%E" => ["%E", "%E"], "%Ey" => %w[24 95], "%OS" => %w[09 59], "%Q" => ["%Q", "%Q"],
        "%5%" => ["    %", "    %"], "%:" => ["%:", "%:"], "%::" => ["%::", "%::"], "%:Y" => ["%:Y", "%:Y"], "%_N" => %w[500000000 000000000],
        "[%F %T.%3L %z]" => ["[2024-03-05 07:08:09.500 +0930]", "[-0005-01-02 23:59:59.000 +0000]"]
      }
      cases.each do |fmt, (a, b)|
        assert_equal a, t.strftime(fmt), fmt
        assert_equal b, u.strftime(fmt), fmt
      end
      ["%5", "%-", "%", "%-5", "a%"].each do |fmt|
        e = assert_raises(ArgumentError) { t.strftime(fmt) }
        assert_equal "invalid format: #{fmt}", e.message
      end
    end

    def test_date_directives
      d = Date.new(2024, 3, 5)
      dt = DateTime.new(2024, 3, 5, 7, 8, 9, "+09:30")
      cases = {
        "%Y-%m-%d" => %w[2024-03-05 2024-03-05], "%F" => %w[2024-03-05 2024-03-05], "%c" => ["Tue Mar  5 00:00:00 2024", "Tue Mar  5 07:08:09 2024"],
        "%z" => ["+0000", "+0930"], "%Z" => ["+00:00", "+09:30"], "%s" => %w[1709596800 1709588289], "%Q" => %w[1709596800000 1709588289000],
        "%5Q" => %w[1709596800000 1709588289000], "%L" => %w[000 000], "%N" => %w[000000000 000000000], "%j" => %w[065 065],
        "%U" => %w[09 09], "%W" => %w[10 10], "%V" => %w[10 10], "%-d/%-m" => ["5/3", "5/3"], "%^A" => %w[TUESDAY TUESDAY],
        "%e" => [" 5", " 5"], "%p" => %w[AM AM], "%I" => %w[12 07], "%+" => ["Tue Mar  5 00:00:00 +00:00 2024", "Tue Mar  5 07:08:09 +09:30 2024"],
        "%v" => [" 5-MAR-2024", " 5-MAR-2024"], "%5" => ["%5", "%5"], "%%Q" => ["%Q", "%Q"]
      }
      cases.each do |fmt, (a, b)|
        assert_equal a, d.strftime(fmt), fmt
        assert_equal b, dt.strftime(fmt), fmt
      end
      assert_equal "Tue, 05 Mar 2024 00:00:00 GMT", d.httpdate
      assert_equal "Mon, 04 Mar 2024 21:38:09 GMT", dt.httpdate
      assert_equal "2024-03-05T07:08:09+09:30", dt.strftime
      assert_equal "#<Date: 2024-03-05 ((2460375j,0s,0n),+0s,2299161j)>", d.inspect
    end
  end
end

# Time.utc, gm and local take numeric Strings and local takes usec, as MRI's (net-ftp's TIME_PARSER, decision 416).
module DateTests
  class TimeStringArgsTest < Minitest::Test
    def test_string_args
      assert_equal(Time.utc(1998, 7, 5, 13, 23, 16), Time.gm("1998", "07", "05", "13", "23", "16"))
      assert_equal(500_000, Time.utc(2024, 5, 6, 7, 8, 9, 500_000).usec)
      t = Time #: untyped
      assert_equal(2024, t.public_send(:utc, "2024", "05", "06", "07", "08", "09", nil).year)
      assert_equal(250_000, Time.local(2024, 1, 1, 0, 0, 0, 250_000).usec)
      assert_equal(7, Time.mktime("1998", "07").month)
    end
  end
end

module DateTests
  class FrozenTimeTest < Minitest::Test
    def frozen_message
      yield
      "nothing raised"
    rescue StandardError => e
      "#{e.class}: #{e.message}"
    end

    def test_utc_and_localtime
      t = Time.at(0, in: "+09:00").freeze
      msg = "FrozenError: can't modify frozen Time: 1970-01-01 09:00:00 +0900"
      assert_equal [msg] * 3, [frozen_message { t.utc }, frozen_message { t.gmtime }, frozen_message { t.localtime("+01:00") }]
      assert_equal "1970-01-01 09:00:00 +0900", t.to_s
      u = Time.at(0).utc.freeze
      assert_equal [u, true], [u.utc, u.frozen?] # nothing to change
      l = Time.at(0).freeze
      assert_same l, l.localtime
    end

    def test_a_copy_is_another_time
      t = Time.at(0, in: "+09:00")
      t.dup.utc
      t.clone.utc
      assert_equal "1970-01-01 09:00:00 +0900", t.to_s
    end

    def test_a_date_is_frozen_when_asked
      d = Date.new(2024, 1, 2)
      refute d.frozen?
      assert d.freeze.frozen?
      refute d.dup.frozen?
    end
  end
end

module DateTests
  # A day of the year, a day of a week, and the mail format; the trace compares every row.
  class DateFormsTest < Minitest::Test
    FORMS = %w[2024-061 2024-W10-3 2024-W10 2024061 2024W103 2024W10 2024-366 2023-366 2024-000 2024-W53-1 2020-W53-7
               2024-W00-1 2024-W10-8 2024-W10-0 2024-W10-3x 2024-061x 2024-1234 2024-06 20240301 2024-061T10:00 2024061T10].freeze

    def test_forms
      rows = FORMS.map { |s| [s, shown { Date.parse(s) }, shown { Date.iso8601(s) }] }
      assert_equal 21, rows.size
      refute_empty rows
      assert_equal ["2024-061", "2024-03-01", "2024-03-01"], rows[0]
      assert_equal rows, rows.dup
    end

    def test_date_time
      assert_equal "2024-03-01T10:11:12+00:00", DateTime.iso8601("2024-061T10:11:12").to_s
      assert_equal "2024-03-06T10:11:12+02:00", DateTime.iso8601("2024-W10-3T10:11:12+02:00").to_s
    end

    def test_mail
      assert_equal "2001-02-03", Date.rfc822("Sat, 3 Feb 2001 00:00:00 +0000").to_s
      assert_equal "2001-02-03", Date.rfc2822("Sat, 3 Feb 2001 23:00:00 -0500").to_s
      assert_equal "2001-02-03", Date.xmlschema("2001-02-03").to_s
      assert_equal "invalid date", shown { Date.rfc822("x") }
    end

    def shown
      yield.to_s
    rescue Date::Error => e
      e.message
    end
  end
end

module DateTests
  # Free-form dates and formats that give only some of the fields (decision 637).
  class PartialDateTest < Minitest::Test
    def shown
      yield.to_s
    rescue Date::Error => e
      e.message
    end

    def test_parse_shapes
      assert_equal "2001-02-03", shown { Date.parse("03-02-2001") }
      assert_equal "2001-02-03", shown { Date.parse("3.2.2001") }
      assert_equal "2001-02-03", shown { Date.parse("2001.02.03") }
      assert_equal "2001-02-03", shown { Date.parse("2001 Feb 3") }
      assert_equal "2001-02-01", shown { Date.parse("Feb-2001") }
      assert_equal "2001-02-03", shown { Date.parse("February 3 2001") }
      assert_equal "2001-02-03", shown { Date.parse("3-Feb-2001") }
      assert_equal "2001-02-03", shown { Date.parse("Feb-3-2001") }
      assert_equal "2024-03-01", shown { Date.parse("5th of March 2024") }
      assert_equal "1999-03-01", shown { Date.parse("March '99") }
      assert_equal "2019-04-30", shown { Date.parse("H31.04.30") }
      assert_equal "2024-03-05", shown { Date.parse("2024-W10-2") }
      assert_equal "2024-03-05", shown { Date.parse("2024-065") }
      assert_equal "2024-03-05", shown { Date.parse("2024065") }
      assert_equal "2024-03-05", shown { Date.parse("202403051020") }
      assert_equal "2024-03-05", shown { Date.parse("24/03/05") }
      assert_equal "1999-01-02", shown { Date.parse("99-1-2") }
      assert_equal "2068-01-02", shown { Date.parse("68-1-2") }
      assert_equal "0099-01-02", shown { Date.parse("0099-01-02") }
      assert_equal "2000-08-28", shown { Date.parse("Sat Aug 28 02:55:00 2000") }
      assert_equal "1999-08-28", shown { Date.parse("Sat Aug 28 02:55:09 +09:00 1999") }
      assert_equal "2024-03-05", shown { Date.parse("x 2024-03-05 y") }
      assert_equal "invalid date", shown { Date.parse("2024-02-30") }
      assert_equal "invalid date", shown { Date.parse("foo") }
      assert_equal "invalid date", shown { Date.parse("") }
    end

    def test_parse_fills_in_today
      year = Date.today.year
      assert_equal Date.new(year, 3, 5), Date.parse("Mar 5")
      assert_equal Date.new(year, 12, 25), Date.parse("12/25")
      assert_equal Date.new(year, 2, 1), Date.parse("February")
      assert_equal 1, Date.parse("Monday").wday
      assert_equal 15, Date.parse("15th").day
      assert_equal Date.today, DateTime.parse("10:20:30").to_date
    end

    def test_datetime_parse
      assert_equal "2024-03-05T10:20:30+09:00", DateTime.parse("Tue Mar 5 10:20:30 +0900 2024").to_s
      assert_equal "2024-03-05T15:00:00+00:00", DateTime.parse("2024-03-05 3pm").to_s
      assert_equal "2024-03-05T10:20:30-05:00", DateTime.parse("2024-03-05 10:20:30 EST").to_s
      assert_equal "2024-03-05T10:20:30-04:00", DateTime.parse("2024-03-05 10:20:30 Eastern Daylight Time").to_s
      assert_equal "2024-03-05T10:20:30+00:00", DateTime.parse("20240305T102030Z").to_s
    end

    def test_strptime_fills_in_today
      year = Date.today.year
      assert_equal Date.new(year, 12, 6), Date.strptime("12/06", "%m/%d")
      assert_equal 6, Date.strptime("06", "%d").day
      assert_equal Date.new(year, 1, 1) + 64, Date.strptime("065", "%j")
      assert_equal Date.new(2024, 1, 1), Date.strptime("2024", "%Y")
      assert_equal Date.new(2024, 5, 1), Date.strptime("2024 5", "%Y %m")
      assert_equal 2, Date.strptime("Tue", "%a").wday
    end

    def test_strptime_weeks_and_epoch
      assert_equal "2024-03-11", Date.strptime("2024 10 1", "%Y %U %w").to_s
      assert_equal "2024-03-04", Date.strptime("2024 10 1", "%Y %W %u").to_s
      assert_equal "2024-03-05", Date.strptime("2024-W10-2", "%G-W%V-%u").to_s
      assert_equal "2024-03-04", Date.strptime("2024-W10", "%G-W%V").to_s
      assert_equal "2024-01-01", Date.strptime("20 24", "%C %y").to_s
      assert_equal "2023-11-14", Date.strptime("1700000000", "%s").to_s
      assert_equal "2024-03-05", Date.strptime("20240305", "%Y%m%d").to_s
      assert_equal "2024-03-05", Date.strptime("2024-03-05 left over", "%F").to_s
      assert_equal "invalid date", shown { Date.strptime("13", "%m") }
      assert_equal "invalid date", shown { Date.strptime("2024 54", "%Y %U") }
      assert_equal "2024-03-05T10:20:00+09:00", DateTime.strptime("2024-03-05 10:20 +0900", "%F %R %z").to_s
    end

    def test_time_strptime
      now = Time.now
      noon = Time.strptime("12:00", "%H:%M")
      assert_equal [now.year, now.month, 12, 0], [noon.year, noon.month, noon.hour, noon.min]
      assert_equal [now.year, 12, 6, 0], [Time.strptime("12/06", "%m/%d")].flat_map { |t| [t.year, t.month, t.day, t.hour] }
      assert_equal 65, Time.strptime("2024 065", "%Y %j").yday
    end
  end
end
