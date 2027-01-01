# rbs_inline: enabled

# No shared IO base (decision 48), so the log device is untyped and dispatched dynamically; see decision 68.
# @frozen_writes
class Logger < Object
  DEBUG = 0
  INFO = 1
  WARN = 2
  ERROR = 3
  FATAL = 4
  UNKNOWN = 5

  SEV_LABEL = %w[DEBUG INFO WARN ERROR FATAL ANY] #: Array[String]
  LEVELS = { "debug" => 0, "info" => 1, "warn" => 2, "error" => 3, "fatal" => 4, "unknown" => 5 } #: Hash[String, Integer]
  DEFAULT_DATETIME_FORMAT = "%Y-%m-%dT%H:%M:%S.%6N" #: String

  attr_accessor :progname #: String?
  attr_reader :formatter #: ((^(String, Time, String?, untyped) -> String) | Logger::Formatter)?
  attr_accessor :datetime_format #: String?

  # MRI's formatter object: subclassed for a format of one's own.
  class Formatter < Object
    attr_accessor :datetime_format #: String?

    #: () -> void
    def initialize
      @datetime_format = nil
    end

    #: (String, Time, String?, untyped) -> String
    def call(severity, time, progname, msg)
      ts = time.strftime(@datetime_format || DEFAULT_DATETIME_FORMAT)
      format("%.1s, [%s #%d] %5s -- %s: %s\n", severity, ts, Process.pid, severity, progname || "", msg2str(msg))
    end

    private

    #: (untyped) -> String
    def msg2str(msg)
      case msg
      when String then msg
      when Exception then "#{msg.message} (#{msg.class})\n#{msg.backtrace&.join("\n")}"
      else msg.inspect
      end
    end
  end

  # MRI's wrapper of the io: a program's subclass is a device of its own, assigned to @logdev (mime-types). A Logger here
  # holds the io itself.
  class LogDevice < Object
    attr_reader :dev #: untyped

    #: (?untyped) -> void
    def initialize(log = nil)
      @dev = log
    end

    # @dynamic
    #: (untyped) -> untyped
    def write(message) = @dev.write(message)

    # @dynamic
    #: () -> untyped
    def close = @dev.close
  end

  #: (untyped, ?level: untyped, ?progname: String?, ?formatter: ((^(String, Time, String?, untyped) -> String) | Logger::Formatter)?, ?datetime_format: String?) -> void
  def initialize(logdev, level: DEBUG, progname: nil, formatter: nil, datetime_format: nil)
    @level = DEBUG
    self.level = level
    @progname = progname
    @formatter = formatter
    @datetime_format = datetime_format
    @logdev = logdev.is_a?(String) ? File.new(logdev, "a") : logdev
  end

  #: (((^(String, Time, String?, untyped) -> String) | Logger::Formatter)?) -> void
  def formatter=(formatter)
    @formatter = formatter
  end

  #: () -> Integer
  def level = @level

  #: (untyped) -> Integer
  def level=(severity)
    if severity.is_a?(Integer)
      @level = severity
    else
      val = LEVELS[severity.to_s.downcase]
      raise ArgumentError, "invalid log level: #{severity}" if val.nil?

      @level = val
    end
    @level
  end

  #: (?untyped) -> bool
  def debug(msg = nil) = add(DEBUG, msg)

  #: () { () -> untyped } -> bool
  def __debug_block
    return true if @logdev.nil? || DEBUG < @level

    __write_entry(DEBUG, yield, @progname)
    true
  end

  #: (?untyped) -> bool
  def info(msg = nil) = add(INFO, msg)

  #: () { () -> untyped } -> bool
  def __info_block
    return true if @logdev.nil? || INFO < @level

    __write_entry(INFO, yield, @progname)
    true
  end

  #: (?untyped) -> bool
  def warn(msg = nil) = add(WARN, msg)

  #: () { () -> untyped } -> bool
  def __warn_block
    return true if @logdev.nil? || WARN < @level

    __write_entry(WARN, yield, @progname)
    true
  end

  #: (?untyped) -> bool
  def error(msg = nil) = add(ERROR, msg)

  #: () { () -> untyped } -> bool
  def __error_block
    return true if @logdev.nil? || ERROR < @level

    __write_entry(ERROR, yield, @progname)
    true
  end

  #: (?untyped) -> bool
  def fatal(msg = nil) = add(FATAL, msg)

  #: () { () -> untyped } -> bool
  def __fatal_block
    return true if @logdev.nil? || FATAL < @level

    __write_entry(FATAL, yield, @progname)
    true
  end

  #: (?untyped) -> bool
  def unknown(msg = nil) = add(UNKNOWN, msg)

  #: () { () -> untyped } -> bool
  def __unknown_block
    return true if @logdev.nil? || UNKNOWN < @level

    __write_entry(UNKNOWN, yield, @progname)
    true
  end

  #: () -> bool
  def debug? = @level <= DEBUG

  #: () -> bool
  def info? = @level <= INFO

  #: () -> bool
  def warn? = @level <= WARN

  #: () -> bool
  def error? = @level <= ERROR

  #: () -> bool
  def fatal? = @level <= FATAL

  # LogDevice#close: the device closed, its errors ignored.
  # @dynamic
  #: () -> nil
  def close
    io = @logdev
    return nil unless io

    begin
      io.close
    rescue StandardError
      nil
    end
    nil
  end

  # MRI's: a nil severity is UNKNOWN; with no message the progname argument is the message.
  #: (Integer?, ?untyped, ?String?) -> bool
  def add(severity, msg = nil, progname = nil)
    sev = severity || UNKNOWN
    return true if @logdev.nil? || sev < @level

    if msg.nil?
      __write_entry(sev, progname, @progname)
    else
      __write_entry(sev, msg, progname || @progname)
    end
    true
  end

  #: (Integer?, ?untyped, ?String?) -> bool
  def log(severity, msg = nil, progname = nil) = add(severity, msg, progname)

  private

  #: (Integer, untyped, String?) -> void
  # @dynamic
  def __write_entry(severity, msg, progname)
    label = SEV_LABEL[severity] || "ANY"
    now = Time.now
    fmtr = @formatter
    line = case fmtr
           when nil then __default_format(label, now, msg, progname)
           when Logger::Formatter then fmtr.call(label, now, progname, msg)
           else fmtr.call(label, now, progname, msg)
           end
    io = @logdev
    return unless io

    io.write(line)
    io.flush if io.respond_to?(:flush)
  end

  #: (String, Time, untyped, String?) -> String
  def __default_format(label, now, msg, progname)
    ts = now.strftime(@datetime_format || DEFAULT_DATETIME_FORMAT)
    format("%.1s, [%s #%d] %5s -- %s: %s\n", label, ts, __pid, label, progname || "", __msg2str(msg))
  end

  #: (untyped) -> String
  def __msg2str(msg)
    case msg
    when String then msg
    when Exception then "#{msg.message} (#{msg.class})"
    else msg.inspect
    end
  end

  #: () -> Integer
  def __pid = %x{ Integer(os.Getpid()) }
end
