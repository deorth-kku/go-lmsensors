# Pure Go Cleanroom Spec for `go-lmsensors`

## Purpose

This document specifies a pure Go replacement for the current CGO-backed
`libsensors` integration used by this repository.

The implementation target is:

- no `import "C"`
- no runtime dependency on system `libsensors`
- no dependency on vendored `lm-sensors` C sources
- same public Go API shape and near-equivalent runtime behavior for the
  currently exposed package features

This spec is intentionally written so that a separate implementation can be
built after removing the vendored C sources.

## Non-Goals

- perfect bug-for-bug ABI compatibility with `libsensors`
- reimplementing every program under lm-sensors `prog/`
- preserving internal C data structures or iteration internals
- supporting non-Linux platforms

## Platform Scope

- Linux only
- Sensor discovery is based on `sysfs`, primarily under `/sys/class/hwmon`
- Configuration files are read from the traditional lm-sensors locations:
  - `/etc/sensors3.conf`
  - fallback `/etc/sensors.conf`
  - additional regular files in `/etc/sensors.d`, sorted by filename

## Public API Compatibility

The following public API must remain available in package `lmsensors`:

- `func Init() error`
- `func Cleanup()`
- `func Get() (*System, error)`
- `func GetChip(name string) (ChipPtr, error)`
- `func Chips(yield func(uint32, ChipPtr) bool)`
- `func (ChipPtr) Name() string`
- `func (ChipPtr) Path() string`
- `func (ChipPtr) Prefix() string`
- `func (ChipPtr) String() string`
- `func (ChipPtr) Bus() string`
- `func (ChipPtr) Addr() string`
- `func (ChipPtr) Adapter() string`
- `func (ChipPtr) Chip() (Chip, error)`
- `func (ChipPtr) Features(yield func(uint32, Feature) bool)`
- `func (Feature) Name() string`
- `func (Feature) Label() string`
- `func (Feature) Type() LmSensorType`
- `func (Feature) GetValue(sub subfeature.SubFeature) (float64, error)`
- `func (Feature) SetValue(sub subfeature.SubFeature, val float64) error`
- `func (Feature) FirstValue() (sub subfeature.SubFeature, val float64, err error)`
- `func (Feature) SubFeatures(yield func(subfeature.SubFeature) bool)`
- `func (Feature) Values(yield func(subfeature.SubFeature, float64) bool)`
- `func (Feature) Sensor() (Sensor, error)`

Existing exported structs and interfaces must remain:

- `System`
- `Chip`
- `Sensor`
- `TempSensor`
- `VoltageSensor`
- `FanSensor`
- `CurrentSensor`
- `IntrusionSensor`
- `UnimplementedSensor`
- `ChipPtr`
- `Feature`
- `SensorErr`
- `SensorErrCode`
- `LmSensorType`
- `LmTempType`

The exported packages `bus` and `subfeature` must also remain and keep the same
constant names and numeric values.

## High-Level Runtime Model

The pure Go backend maintains an in-memory snapshot populated by `Init()`:

- discovered buses
- discovered chips
- features and subfeatures for each chip
- parsed configuration rules

`Cleanup()` releases this snapshot and returns the package to an uninitialized
state.

`Init()` may be called again after `Cleanup()` to reload sysfs and config state.

The implementation may use package-global state guarded by a mutex.
Thread-safety should be at least:

- concurrent readers after successful `Init()` are safe
- `Init()` and `Cleanup()` must not race with readers

Recommended state machine:

- zero state: uninitialized
- `Init()` from zero state:
  - parse config
  - discover buses
  - discover chips/features/subfeatures
  - publish a complete immutable snapshot
- `Init()` while already initialized:
  - either replace the snapshot atomically or return success after rebuilding
  - no partial mutation of the live snapshot
- `Cleanup()`:
  - clear the published snapshot
  - future reads behave as empty or not-initialized according to the current
    API contract

Recommended behavior for calls before `Init()`:

- `Chips()` yields nothing
- `Get()` returns an empty `System` and no error
- `GetChip()` parses the name but fails to resolve it and returns
  `ErrSensorChipName`

This matches the least surprising current behavior and avoids panics.

## Discovery Rules

### Sysfs Presence Check

Initialization should fail with `ErrSensorKernel` if `/sys` is unavailable or
is not a sysfs mount.

Implementation note:

- `unix.Statfs("/sys", &st)` and compare `st.Type` with `0x62656572`

### Bus Discovery

Populate I2C adapter names from:

1. `/sys/class/i2c-adapter`
2. fallback `/sys/bus/i2c/devices`

Recognize entries named `i2c-<nr>`.

Adapter name resolution order:

1. `<entry>/name`
2. `<entry>/device/name`

Ignore adapter number `9191` as legacy ISA pseudo-bus.

### Chip Discovery

Primary enumeration root:

- `/sys/class/hwmon/*`

Fallback compatibility mode:

- `/sys/bus/i2c/devices/*`

For each candidate hwmon device:

1. determine hwmon path
2. read `name`
3. resolve associated real device path via `<hwmon>/device` symlink when
   present
4. derive bus type and address
5. scan regular files under the active attribute directory
6. map filenames to features and subfeatures

If the class device has no readable attributes of interest, a second probe may
use the resolved device directory itself as the attribute directory.

If no device link exists, treat the chip as `VIRTUAL`.

If the bus type cannot be classified from the device ancestry, also treat it as
`VIRTUAL`.

### Bus Type Classification

Supported bus types:

- `I2C`
- `ISA`
- `PCI`
- `SPI`
- `VIRTUAL`
- `ACPI`
- `HID`
- `MDIO`
- `SCSI`

Classification rules:

- `i2c`: device name `<bus>-<addrhex>`
  - if bus is `9191`, classify as `ISA`
  - else `I2C`
  - additionally, if adapter name starts with `ISA `, classify as `ISA`
- `spi`: device name `spi<bus>.<addr>`
- `pci`: device name `<domain>:<bus>:<slot>.<fn>`
  - packed address `(domain << 16) + (bus << 8) + (slot << 3) + fn`
- `platform` and `of_platform`: classify as `ISA`
  - optional numeric suffix after `.` or `:` becomes address, else `0`
- `acpi`: classify as `ACPI`, address `0`
- `hid`: device name `<bus>:<vendor>:<product>.<id>`
  - bus number is first field
  - address is `id`
- `mdio_bus`: address parsed from suffix after `:`, else `0`
- `scsi`: device name `<host>:<channel>:<target>:<lunhex>`
  - bus number is `host`
  - address `(channel << 8) + (target << 4) + lun`

## Public Naming Rules

### Chip Name

Chip textual name format:

- `prefix-bus-addr`
- for buses with number: `prefix-bus-nr-addr`

Address formatting:

- ISA and PCI: 4 lowercase hex digits
- I2C: 2 lowercase hex digits
- all others: lowercase hex without fixed width

### Bus String

Public `ChipPtr.Bus()` returns lowercase enum name:

- `isa`
- `pci`
- `i2c-<nr>`
- `spi-<nr>`
- `virtual`
- `acpi`
- `hid-<nr>`
- `mdio`
- `scsi-<nr>`

### Adapter String

When no discovered adapter name exists, use:

- ISA: `ISA adapter`
- PCI: `PCI adapter`
- SPI: `SPI adapter`
- VIRTUAL: `Virtual device`
- ACPI: `ACPI interface`
- HID: `HID adapter`
- MDIO: `MDIO adapter`
- SCSI: `SCSI adapter`

## Public String Semantics

The generated `String()` output for enums must remain stable because users may
rely on it in logs or tests.

Expected `LmSensorType.String()` labels:

- `Voltage`
- `Fan`
- `Temperature`
- `Power`
- `Energy`
- `Current`
- `Humidity`
- `VID`
- `Intrusion`
- `BeepEnable`
- `Unhandled`

Expected `LmTempType.String()` labels:

- `Disabled`
- `CPUDiode`
- `Transistor`
- `ThermalDiode`
- `Thermistor`
- `AMDSI`
- `IntelPECI`
- `Unknown`

Expected `SensorErrCode.String()` labels:

- `ErrSensorWildcards`
- `ErrSensorNoEntry`
- `ErrSensorAccessR`
- `ErrSensorKernel`
- `ErrSensorDivZero`
- `ErrSensorChipName`
- `ErrSensorBusName`
- `ErrSensorParse`
- `ErrSensorAccessW`
- `ErrSensorIO`
- `ErrSensorRecursion`
- `ErrSensorAny`

`Chip.String()` formatting must remain:

- `"<Type> at <Bus>:<Address>"`

`ChipPtr.String()` must equal `ChipPtr.Name()`.

## Feature and Subfeature Mapping

### Feature Families

Public `LmSensorType` values:

- `Voltage = 0x00`
- `Fan = 0x01`
- `Temperature = 0x02`
- `Power = 0x03`
- `Energy = 0x04`
- `Current = 0x05`
- `Humidity = 0x06`
- `VID = 0x10`
- `Intrusion = 0x11`
- `BeepEnable = 0x18`
- `Unhandled = math.MaxInt32`

### Subfeature Value Encoding

Public subfeature numeric values must match lm-sensors convention.

Encoding rules:

- main families: `featureType << 8 | offset`
- alarm/boolean secondary entries in the main families use bit `0x80`
- special families `VID`, `INTRUSION`, `BEEP_ENABLE` use direct `<< 8`
  patterns

The `subfeature` package should no longer derive values from C. It should use
literal constants matching the current exported values.

The `bus` package should also use literal values:

- `ANY = -1`
- `I2C = 0`
- `ISA = 1`
- `PCI = 2`
- `SPI = 3`
- `VIRTUAL = 4`
- `ACPI = 5`
- `HID = 6`
- `MDIO = 7`
- `SCSI = 8`

`LmTempType` literal values:

- `Disabled = 0`
- `CPUDiode = 1`
- `Transistor = 2`
- `ThermalDiode = 3`
- `Thermistor = 4`
- `AMDSI = 5`
- `IntelPECI = 6`
- `Unknown = math.MaxInt32`

### Filename Recognition

Recognize these filename families:

- `temp%d_<name>`
- `in%d_<name>`
- `fan%d_<name>`
- `cpu%d_<name>`
- `power%d_<name>`
- `curr%d_<name>`
- `energy%d_<name>`
- `intrusion%d_<name>`
- `humidity%d_<name>`
- special case `beep_enable`

Recognized suffix mappings:

- `temp`: `input`, `max`, `max_hyst`, `min`, `min_hyst`, `crit`,
  `crit_hyst`, `lcrit`, `lcrit_hyst`, `emergency`, `emergency_hyst`,
  `lowest`, `highest`, `alarm`, `min_alarm`, `max_alarm`, `crit_alarm`,
  `emergency_alarm`, `lcrit_alarm`, `fault`, `type`, `offset`, `beep`
- `in`: `input`, `min`, `max`, `lcrit`, `crit`, `average`, `lowest`,
  `highest`, `alarm`, `min_alarm`, `max_alarm`, `lcrit_alarm`,
  `crit_alarm`, `beep`
- `fan`: `input`, `min`, `max`, `div`, `pulses`, `alarm`,
  `min_alarm`, `max_alarm`, `fault`, `beep`
- `power`: `average`, `average_highest`, `average_lowest`, `input`,
  `input_highest`, `input_lowest`, `cap`, `cap_hyst`, `cap_alarm`,
  `alarm`, `max`, `min`, `min_alarm`, `max_alarm`, `crit`, `lcrit`,
  `crit_alarm`, `lcrit_alarm`, `average_interval`
- `curr`: `input`, `min`, `max`, `lcrit`, `crit`, `average`,
  `lowest`, `highest`, `alarm`, `min_alarm`, `max_alarm`,
  `lcrit_alarm`, `crit_alarm`, `beep`
- `energy`: `input`
- `humidity`: `input`
- `cpu`: `vid`
- `intrusion`: `alarm`, `beep`

### Channel Number Adjustment

After parsing the `%d` channel:

- for `fan`, `temp`, `power`, `energy`, `curr`, `humidity`, subtract 1
- for `in`, `cpu`, `intrusion`, keep channel as-is

Reject negative channels or unreasonably large channels.
A limit of `1024` channels is sufficient.

### Feature Grouping

Subfeatures sharing family and logical channel form one feature.

Feature name rules:

- for `in`, `fan`, `temp`, `power`, `energy`, `curr`, `humidity`,
  `intrusion`: feature name is filename prefix before the first underscore,
  e.g. `temp1`, `in0`
- for `cpu_vid` and `beep_enable`, the feature name is the full filename stem

Within each feature:

- preserve subfeature order by numeric subfeature value
- `Feature.FirstValue()` returns the first subfeature in that order

Feature iteration order inside a chip:

- sort by first subfeature numeric index as discovered after grouping
- this should be deterministic for the same sysfs tree

Chip iteration order:

- deterministic order is required
- sort by chip public name `ChipPtr.Name()` unless the implementation keeps a
  naturally deterministic discovery order
- whichever order is chosen, it must remain stable across runs for the same
  sysfs fixture

## Read/Write Semantics

### Attribute Modes

Read and write support derive from file mode bits on the sysfs attribute file:

- readable if owner-read bit is set
- writable if owner-write bit is set

### Raw-to-Public Scaling

When reading sysfs values, divide raw numeric values by:

- `1000` for:
  - `IN_INPUT`
  - `TEMP_INPUT`
  - `CURR_INPUT`
  - `HUMIDITY_INPUT`
  - `POWER_AVERAGE_INTERVAL`
  - `VID`
  - `TEMP_OFFSET`
- `1000000` for:
  - `POWER_AVERAGE`
  - `ENERGY_INPUT`
- `1` for everything else, including `FAN_INPUT`

For write operations, apply the inverse multiplier before formatting.

Writes should use integer formatting after scaling, matching current behavior.

### Labels

Feature label resolution order:

1. latest matching `label` rule from parsed configuration
2. sysfs `<feature>_label` file content without trailing newline
3. feature name itself

Public `Feature.Label()` should return `""` only on severe internal failure.
Normal fallback should always produce a non-empty label.

When reading a sysfs `_label` file:

- trim one trailing `\n` if present
- do not trim other whitespace

### Ignore Rules

If the latest matching config rules mark a feature as ignored:

- `ChipPtr.Features()` must skip it
- `ChipPtr.Chip()` must omit it from `Chip.Sensors`

### Compute Rules

A compute rule attaches to a feature name and consists of two expressions:

- `from_proc`: transforms raw sysfs value to public value on read
- `to_proc`: transforms requested public value to raw sysfs value on write

Compute rules apply only to subfeatures that are marked as mappable:

- all main-family non-alarm subfeatures below `VID`
- alarm, fault, beep, and other special subfeatures are not compute-mapped

### Set Rules

`sensors_do_chip_sets` is not currently exposed directly, but the internal
engine should still be able to support config-driven write expressions because
it simplifies parity. It is acceptable to defer any direct public wrapper for
this as long as `Feature.SetValue` behaves correctly.

## Configuration File Semantics

### Files to Load

During `Init()` with default config loading:

1. load `/etc/sensors3.conf` if present
2. else load `/etc/sensors.conf` if present
3. load every non-hidden regular file in `/etc/sensors.d`, sorted by filename

Missing files or directories are not errors.

Unreadable existing config files are parse errors.

Recommended internal option:

- keep config root paths in package-private variables so tests can redirect
  config loading to `testdata` without touching the public API

### Grammar

Supported top-level statements:

- `bus <bus-id> <adapter-name>`
- `chip <chip-name> [<chip-name> ...]`
- `label <feature-name> <string-or-name>`
- `set <subfeature-name> <expression>`
- `compute <feature-name> <expression> , <expression>`
- `ignore <feature-name>`

Whitespace and comments:

- `#` starts a comment to end of line
- escaped newlines are allowed in statement bodies
- quoted strings use `"` with C-like escapes:
  - `\a \b \f \n \r \t \v`
  - any other `\x` sequence becomes literal `x`

Expressions support:

- floating literals
- variable reference by subfeature name
- source value `@`
- binary `+ - * /`
- unary negation `-`
- unary exp prefix `^`
- unary log prefix `` ` ``
- parentheses

Operator precedence:

1. unary `^` and `` ` ``
2. unary `-`
3. `* /`
4. `+ -`

Lexer details that should be preserved:

- top-level keywords are only recognized at the beginning of a logical line
- bare invalid leading tokens at top level are parse errors
- unquoted identifiers are `[[:alnum:]_]+`
- numeric tokens accept:
  - `10`
  - `10.4`
  - `.4`
- numeric tokens do not accept:
  - `10.`

Quoted string details:

- `""` immediately followed by another quoted string without separating
  whitespace is a parse error
- newline before a closing `"` is a parse error
- EOF before a closing `"` is a parse error

### Chip Name Parsing

Accepted chip-name patterns:

- `prefix-i2c-bus-addr`
- `prefix-spi-bus-addr`
- `prefix-hid-bus-addr`
- `prefix-scsi-bus-addr`
- `prefix-isa-addr`
- `prefix-pci-addr`
- `prefix-virtual-addr`
- `prefix-acpi-addr`
- `prefix-mdio-addr`
- wildcard forms using `*`

For public `GetChip(name string)`:

- parse according to the same syntax
- reject any wildcard with `ErrSensorWildcards`
- for buses without numbered instances, normalize `bus.nr = 0`
- resolve the chip against current discovered chips
- if no matching path is found, return `ErrSensorChipName`

### Bus ID Parsing

Supported config `bus` identifiers:

- `i2c-<decimal>`

Anything else is `ErrSensorBusName`.

### Matching Semantics

Two chip descriptors match if every non-wildcard field agrees:

- prefix
- bus type
- bus number
- address

When multiple config blocks match a chip:

- search from latest declared block to earliest
- labels, ignores, computes, and sets use the latest matching declaration first

This “latest wins” rule applies independently by statement kind.

### Bus Substitution

Config `bus` declarations map symbolic config I2C buses to discovered adapter
numbers by adapter name equality.

If a referenced config bus name is undeclared:

- report parse error
- mark the chip rule unusable

If declared but no live adapter with matching name exists:

- silently ignore that chip rule for runtime matching

## Error Model

Public `SensorErrCode` values must be literal:

- `ErrSensorWildcards = -1`
- `ErrSensorNoEntry = -2`
- `ErrSensorAccessR = -3`
- `ErrSensorKernel = -4`
- `ErrSensorDivZero = -5`
- `ErrSensorChipName = -6`
- `ErrSensorBusName = -7`
- `ErrSensorParse = -8`
- `ErrSensorAccessW = -9`
- `ErrSensorIO = -10`
- `ErrSensorRecursion = -11`
- `ErrSensorAny = math.MaxInt32`

Behavioral expectations:

- reading unknown subfeature: `ErrSensorNoEntry`
- writing unknown subfeature: `ErrSensorNoEntry`
- reading unreadable subfeature: `ErrSensorAccessR`
- writing unwritable subfeature: `ErrSensorAccessW`
- sysfs I/O failure during read/write: `ErrSensorIO` or `ErrSensorKernel`
- division by zero in expression: `ErrSensorDivZero`
- recursive variable expansion depth >= 8: `ErrSensorRecursion`
- config parse failure: `ErrSensorParse`

`Feature.GetValue` and `Feature.SetValue` should continue returning error
wrappers compatible with the existing `SensorErr` behavior.

`sensorErr` compatibility requirements:

- it implements `error`
- it implements `SensorErr`
- `SubFeature()` returns the subfeature involved
- `Code()` returns the `SensorErrCode`
- `errors.Is(err, ErrSensorAccessR)` and similar must work
- `errors.Is(err, someSubfeature)` must work

`setSensorErr` compatibility requirements:

- wraps the same `SensorErr` payload
- message prefix indicates set failure instead of get failure

Error aggregation for `Get()` and `ChipPtr.Chip()`:

- continue to collect multiple read errors
- still return partial successful data
- aggregate error string format does not need byte-for-byte stability, but it
  must contain per-item context like `chip=<id>` or `feature=<label>`

## Sensor Construction Semantics

`Feature.Sensor()` builds public sensor implementations as follows:

- use `Feature.Label()` as sensor name
- use `Feature.FirstValue()` as primary value
- map by `Feature.Type()`:
  - `Temperature` -> `TempSensor`
    - also read `TEMP_TYPE`; if unavailable use `Unknown`
  - `Voltage` -> `VoltageSensor`
  - `Fan` -> `FanSensor`
  - `Current` -> `CurrentSensor`
  - `Intrusion` -> `IntrusionSensor`
    - `alarm = primaryValue != 0`
    - `Beep = INTRUSION_BEEP != 0` if readable, else false
  - all others -> `UnimplementedSensor`

Formatting and units must stay as currently implemented.

Concrete formatting rules:

- `TempSensor.Rendered()`: `strconv.FormatFloat(v, 'f', 0, 64)`
- `VoltageSensor.Rendered()`: `strconv.FormatFloat(v, 'f', 2, 64)`
- `FanSensor.Rendered()`: `strconv.FormatFloat(v, 'f', 0, 64)`
- `CurrentSensor.Rendered()`: `strconv.FormatFloat(v, 'f', 2, 64)`
- `TempSensor.Unit()`: `°C`
- `VoltageSensor.Unit()`: `V`
- `FanSensor.Unit()`: `min⁻¹`
- `CurrentSensor.Unit()`: `A`
- `IntrusionSensor.Unit()`: `""`

## Required Internal Data Model

The implementation does not need to mimic C structs, but it must be able to
represent:

- discovered chips with stable iteration order
- features per chip
- subfeatures per feature
- subfeature numeric type
- subfeature name
- read/write flags
- feature-to-subfeature mapping
- config blocks with line/file metadata
- expression trees

`ChipPtr` and `Feature` may be reimplemented as lightweight Go wrappers over
internal indices or pointers.

Recommended internal structs:

```go
type snapshot struct {
    chips []*chipRecord
    chipByName map[string]*chipRecord
    buses []busRecord
    config configDB
}

type chipRecord struct {
    name string
    prefix string
    path string
    busType int16
    busNr int16
    addr int
    adapter string
    features []*featureRecord
    subfeatures []*subfeatureRecord
}

type featureRecord struct {
    name string
    label string
    typ uint32
    firstSub int
    subs []*subfeatureRecord
    ignored bool
}

type subfeatureRecord struct {
    name string
    typ uint32
    number int
    mapping int
    readable bool
    writable bool
    computeMapped bool
}
```

This is only a recommendation, not a requirement.

## Recommended Internal Interfaces

Suggested internal seams to make testing easy:

```go
type fsys interface {
    ReadDir(name string) ([]fs.DirEntry, error)
    ReadFile(name string) ([]byte, error)
    Stat(name string) (fs.FileInfo, error)
    Open(name string) (fs.File, error)
    Readlink(name string) (string, error)
    EvalSymlinks(path string) (string, error)
    Statfs(path string) (int64, error)
}
```

Alternative approach:

- use the real OS directly in production code
- keep package-private function variables for `readDir`, `readFile`, `stat`,
  `evalSymlinks`, and `statfs` so tests can stub them

Recommended package-private configurable roots:

- `sysfsRoot = "/sys"`
- `defaultConfigFile = "/etc/sensors3.conf"`
- `altConfigFile = "/etc/sensors.conf"`
- `configDir = "/etc/sensors.d"`

## Recommended Package Layout

One reasonable structure:

- `internal/purego/state.go`
- `internal/purego/sysfs.go`
- `internal/purego/config_lexer.go`
- `internal/purego/config_parser.go`
- `internal/purego/eval.go`
- `internal/purego/model.go`

This is not mandatory.

## Acceptance Criteria

The pure Go implementation is acceptable if it satisfies all of:

1. `go test ./...` passes without CGO
2. package builds with `CGO_ENABLED=0`
3. `Init`, `Get`, `GetChip`, `Feature.GetValue`, and `Feature.SetValue` work on
   a normal Linux hwmon system
4. labels, ignore rules, and compute rules from standard lm-sensors config are
   honored
5. exported numeric constants in `subfeature` and `SensorErrCode` remain stable
6. implementation compiles and tests pass with vendored C sources removed
7. implementation does not import or shell out to external `sensors`

## Suggested Test Matrix

### Unit Tests

- chip-name parser
- bus-id parser
- subfeature filename parser
- scaling table
- expression parser and evaluator
- recursion detection
- config precedence rules
- adapter-name fallback rules

### Filesystem Fixture Tests

Use fake sysfs trees under testdata to cover:

- plain hwmon virtual devices
- i2c adapters with names
- PCI devices
- hwmon class device requiring fallback from class dir to device dir
- readable vs writable attributes
- `_label` file handling

Recommended fixture pattern:

- `testdata/sysfs/<case>/...`
- `testdata/config/<case>/...`
- helper that points package-private roots at those directories

### Config Fixture Tests

- basic `chip` + `label`
- `ignore`
- `compute`
- `bus` substitution success
- `bus` substitution missing declaration
- quoted string escapes
- syntax errors with file and line reporting

## Cleanroom Rule

After this spec is accepted, implementation should proceed without consulting
the vendored lm-sensors C sources. Existing public Go API files in this repo may
be used as the compatibility target, but the pure Go backend should be treated
as a fresh implementation derived from this behavioral specification.

## Implementation Hints That Do Not Violate Cleanroom

- prefer literal constants over generated-from-C constants
- keep sysfs parsing table-driven
- make config parsing independent from discovery so both can be tested in
  isolation
- build an immutable snapshot, then expose lightweight handles into it
- avoid storing direct pointers into slices that may later reallocate
- normalize all paths with `filepath.Clean`
- use `strconv.ParseFloat` instead of locale-dependent parsing
- use `errors.Is` compatible wrappers for public parity
- treat partial sensor read failure as non-fatal for collection APIs

## Delivery Checklist

Before declaring the rewrite complete, verify all of:

- `grep -R 'import "C"'` returns no matches in project Go files
- `go test ./...` passes
- `CGO_ENABLED=0 go test ./...` passes
- `go test` still passes after deleting vendored lm-sensors sources
- exported constant values in `bus`, `subfeature`, `LmSensorType`,
  `LmTempType`, and `SensorErrCode` match this spec
