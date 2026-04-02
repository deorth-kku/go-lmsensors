/*
 * go-lmsensors
 *
 * Copyright (c) 2021 Matt Turner.
 */

package lmsensors

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"

	"github.com/mt-inside/go-lmsensors/bus"
	sf "github.com/mt-inside/go-lmsensors/subfeature"
)

// LmSensorType is the type of sensor (eg Temperature or Fan RPM)
//
//go:generate stringer -type=LmSensorType
type LmSensorType uint32

const (
	Voltage     LmSensorType = 0x00
	Fan         LmSensorType = 0x01
	Temperature LmSensorType = 0x02
	Power       LmSensorType = 0x03
	Energy      LmSensorType = 0x04
	Current     LmSensorType = 0x05
	Humidity    LmSensorType = 0x06

	VID       LmSensorType = 0x10
	Intrusion LmSensorType = 0x11

	BeepEnable LmSensorType = 0x18

	Unhandled LmSensorType = math.MaxInt32
)

// System contains all the chips, and all their sensors, in the system
type System struct {
	Chips map[string]*Chip
}

// Chip represents a hardware monitoring chip, which has one or more sensors attached, possibly of different types.
type Chip struct {
	ID      string
	Type    string
	Bus     string
	Address string
	Adapter string

	Sensors map[string]Sensor
}

func (c *Chip) String() string {
	return fmt.Sprintf("%s at %s:%s", c.Type, c.Bus, c.Address)
}

// Sensor represents one monitoring sensor, its type (temperature, voltage, etc), and its reading.
type Sensor interface {
	fmt.Stringer

	GetName() string
	Rendered() string
	Unit() string
	Alarm() bool
}

type baseSensor struct {
	Name  string
	Value float64
}

func (s *baseSensor) GetName() string {
	return s.Name
}

// LmTempType is the type of temperature sensor (eg Thermistor or Diode)
//
//go:generate stringer -type=LmTempType
type LmTempType int

const (
	Disabled     LmTempType = 0
	CPUDiode     LmTempType = 1
	Transistor   LmTempType = 2
	ThermalDiode LmTempType = 3
	Thermistor   LmTempType = 4
	AMDSI        LmTempType = 5
	IntelPECI    LmTempType = 6

	Unknown LmTempType = math.MaxInt32
)

type TempSensor struct {
	baseSensor

	TempType LmTempType
}

func (s *TempSensor) Rendered() string {
	return strconv.FormatFloat(s.Value, 'f', 0, 64)
}

func (s *TempSensor) Unit() string {
	return "°C"
}

func (s *TempSensor) Alarm() bool {
	return false
}

func (s *TempSensor) String() string {
	var ret strings.Builder
	fmt.Fprintf(&ret, "%s: %s%s", s.Name, s.Rendered(), s.Unit())
	if s.TempType != Unknown {
		fmt.Fprintf(&ret, " (%s)", s.TempType)
	}
	return ret.String()
}

type VoltageSensor struct {
	baseSensor
}

func (s *VoltageSensor) Rendered() string {
	return strconv.FormatFloat(s.Value, 'f', 2, 64)
}

func (s *VoltageSensor) Unit() string {
	return "V"
}

func (s *VoltageSensor) Alarm() bool {
	return false
}

func (s *VoltageSensor) String() string {
	return fmt.Sprintf("%s: %s%s", s.Name, s.Rendered(), s.Unit())
}

type FanSensor struct {
	baseSensor
}

func (s *FanSensor) Rendered() string {
	return strconv.FormatFloat(s.Value, 'f', 0, 64)
}

func (s *FanSensor) Unit() string {
	return "min⁻¹"
}

func (s *FanSensor) Alarm() bool {
	return false
}

func (s *FanSensor) String() string {
	return fmt.Sprintf("%s: %s%s", s.Name, s.Rendered(), s.Unit())
}

type CurrentSensor struct {
	baseSensor
}

func (s *CurrentSensor) Rendered() string {
	return strconv.FormatFloat(s.Value, 'f', 2, 64)
}

func (s *CurrentSensor) Unit() string {
	return "A"
}

func (s *CurrentSensor) Alarm() bool {
	return false
}

func (s *CurrentSensor) String() string {
	return fmt.Sprintf("%s: %s%s", s.Name, s.Rendered(), s.Unit())
}

type IntrusionSensor struct {
	Name  string
	Beep  bool
	alarm bool
}

func (s *IntrusionSensor) GetName() string {
	return s.Name
}

func (s *IntrusionSensor) Rendered() string {
	return strconv.FormatBool(s.Beep)
}

func (s *IntrusionSensor) Unit() string {
	return ""
}

func (s *IntrusionSensor) Alarm() bool {
	return s.alarm
}

func (s *IntrusionSensor) String() string {
	return fmt.Sprintf("%s: %s", s.Name, s.Rendered())
}

type UnimplementedSensor struct {
	Feature
}

func (s *UnimplementedSensor) GetName() string {
	return s.Name()
}

func (s *UnimplementedSensor) Rendered() string {
	return "0.00"
}

func (s *UnimplementedSensor) Unit() string {
	return "TODO"
}

func (s *UnimplementedSensor) Alarm() bool {
	return false
}

func (s *UnimplementedSensor) String() string {
	return fmt.Sprintf("[UNIMPLEMENTED SENSOR TYPE: %s; name: %s]", s.Type(), s.Name())
}

var (
	stateMu sync.RWMutex
	state   *snapshot

	sysfsRoot         = "/sys"
	defaultConfigFile = "/etc/sensors3.conf"
	altConfigFile     = "/etc/sensors.conf"
	configDir         = "/etc/sensors.d"
	statfsFunc        = unix.Statfs
)

type snapshot struct {
	chips      []*chipRecord
	chipByName map[string]*chipRecord
	adapters   map[int]string
}

type chipRecord struct {
	name    string
	prefix  string
	path    string
	busType bus.Type
	busNr   int
	addr    int
	adapter string

	features []*featureRecord
}

type featureRecord struct {
	chip    *chipRecord
	name    string
	label   string
	labeled bool
	order   int
	typ     LmSensorType
	ignored bool
	compute *computeRule
	sets    map[sf.SubFeature]expr
	subs    []*subfeatureRecord
}

type subfeatureRecord struct {
	feature       *featureRecord
	name          string
	typ           sf.SubFeature
	path          string
	readable      bool
	writable      bool
	computeMapped bool
}

type chipPattern struct {
	prefix      string
	prefixAny   bool
	busType     bus.Type
	busTypeAny  bool
	busNr       int
	busNrAny    bool
	addr        int
	addrAny     bool
	configBusID string
}

type configDB struct {
	busDecls   map[string]string
	chipBlocks []configChipBlock
}

type configChipBlock struct {
	patterns []chipPattern
	labels   []labelRule
	ignores  []ignoreRule
	computes []computeRuleDecl
	sets     []setRuleDecl
}

type labelRule struct {
	feature string
	value   string
}

type ignoreRule struct {
	feature string
}

type computeRuleDecl struct {
	feature  string
	fromProc expr
	toProc   expr
}

type computeRule struct {
	fromProc expr
	toProc   expr
}

type setRuleDecl struct {
	subfeature string
	value      expr
}

type expr interface {
	eval(func(string, int) (float64, error), float64) (float64, error)
}

type numExpr float64
type srcExpr struct{}
type varExpr string

type unaryExpr struct {
	op byte
	x  expr
}

type binaryExpr struct {
	op          byte
	left, right expr
}

func (n numExpr) eval(_ func(string, int) (float64, error), _ float64) (float64, error) {
	return float64(n), nil
}

func (srcExpr) eval(_ func(string, int) (float64, error), v float64) (float64, error) {
	return v, nil
}

func (v varExpr) eval(lookup func(string, int) (float64, error), _ float64) (float64, error) {
	return lookup(string(v), 0)
}

func (u unaryExpr) eval(lookup func(string, int) (float64, error), src float64) (float64, error) {
	v, err := u.x.eval(lookup, src)
	if err != nil {
		return 0, err
	}
	switch u.op {
	case '-':
		return -v, nil
	case '^':
		return math.Exp(v), nil
	case '`':
		if v == 0 {
			return 0, ErrSensorDivZero
		}
		return math.Log(v), nil
	default:
		return 0, ErrSensorParse
	}
}

func (b binaryExpr) eval(lookup func(string, int) (float64, error), src float64) (float64, error) {
	left, err := b.left.eval(lookup, src)
	if err != nil {
		return 0, err
	}
	right, err := b.right.eval(lookup, src)
	if err != nil {
		return 0, err
	}
	switch b.op {
	case '+':
		return left + right, nil
	case '-':
		return left - right, nil
	case '*':
		return left * right, nil
	case '/':
		if right == 0 {
			return 0, ErrSensorDivZero
		}
		return left / right, nil
	default:
		return 0, ErrSensorParse
	}
}

// Init initialises the pure-Go backend by loading config and reading sysfs.
func Init() error {
	snap, err := buildSnapshot()
	if err != nil {
		return err
	}
	stateMu.Lock()
	state = snap
	stateMu.Unlock()
	return nil
}

// Cleanup releases the in-memory snapshot.
func Cleanup() {
	stateMu.Lock()
	state = nil
	stateMu.Unlock()
}

// Get fetches all the chips, all their sensors, and all their values.
// Get returns an error whenever there are any sensors failed to read, while other sensors value would be available in [System].
func Get() (*System, error) {
	sys := &System{Chips: make(map[string]*Chip)}
	return sys, collectError(func(yield func(string, error) bool) {
		for _, chipptr := range Chips {
			chip, err := chipptr.Chip()
			sys.Chips[chip.ID] = &chip
			if err != nil && !yield("chip="+chip.ID, err) {
				return
			}
		}
	})
}

type ChipPtr struct {
	rec *chipRecord
}

func (chip ChipPtr) Name() string {
	if chip.rec == nil {
		return ""
	}
	return chip.rec.name
}

func (chip ChipPtr) Path() string {
	if chip.rec == nil {
		return ""
	}
	return chip.rec.path
}

func (chip ChipPtr) Prefix() string {
	if chip.rec == nil {
		return ""
	}
	return chip.rec.prefix
}

func (chip ChipPtr) String() string {
	return chip.Name()
}

func (chip ChipPtr) Bus() string {
	if chip.rec == nil {
		return ""
	}
	switch chip.rec.busType {
	case bus.I2C:
		return "i2c-" + strconv.Itoa(chip.rec.busNr)
	case bus.SPI:
		return "spi-" + strconv.Itoa(chip.rec.busNr)
	case bus.HID:
		return "hid-" + strconv.Itoa(chip.rec.busNr)
	case bus.SCSI:
		return "scsi-" + strconv.Itoa(chip.rec.busNr)
	default:
		return strings.ToLower(chip.rec.busType.String())
	}
}

func (chip ChipPtr) addrfmt() string {
	if chip.rec == nil {
		return "%x"
	}
	switch chip.rec.busType {
	case bus.ISA, bus.PCI:
		return "%04x"
	case bus.I2C:
		return "%02x"
	default:
		return "%x"
	}
}

func (chip ChipPtr) Addr() string {
	if chip.rec == nil {
		return ""
	}
	return fmt.Sprintf(chip.addrfmt(), chip.rec.addr)
}

func (chip ChipPtr) Adapter() string {
	if chip.rec == nil {
		return ""
	}
	return chip.rec.adapter
}

// Chip will return an error if any of its sensors failed to read. However, the returned [Chip] struct is still valid in such case.
func (chip ChipPtr) Chip() (Chip, error) {
	ch := Chip{
		ID:      chip.Name(),
		Type:    chip.Prefix(),
		Bus:     chip.Bus(),
		Address: chip.Addr(),
		Adapter: chip.Adapter(),
		Sensors: make(map[string]Sensor),
	}
	return ch, collectError(func(yield func(string, error) bool) {
		for _, feat := range chip.Features {
			reading, err := feat.Sensor()
			name := feat.Label()
			ch.Sensors[name] = reading
			if err != nil && !yield("feature="+name, err) {
				return
			}
		}
	})
}

// Feature is an iterator for range over all features for the chip, and it's the only way to create a valid [Feature] object.
func (chip ChipPtr) Features(yield func(uint32, Feature) bool) {
	if chip.rec == nil {
		return
	}
	for i, feature := range chip.rec.features {
		if feature.ignored {
			continue
		}
		if !yield(uint32(i+1), Feature{rec: feature}) {
			return
		}
	}
}

// Chips is an iterator for range over all chips. As they are detected in [Init].
func Chips(yield func(uint32, ChipPtr) bool) {
	snap := currentSnapshot()
	if snap == nil {
		return
	}
	for i, chip := range snap.chips {
		if !yield(uint32(i+1), ChipPtr{rec: chip}) {
			return
		}
	}
}

// GetChip create a [ChipPtr] from a name.
func GetChip(name string) (ChipPtr, error) {
	pat, err := parseChipPattern(name, false)
	if err != nil {
		return ChipPtr{}, err
	}
	if pat.prefixAny || pat.busTypeAny || pat.busNrAny || pat.addrAny {
		return ChipPtr{}, ErrSensorWildcards
	}
	snap := currentSnapshot()
	if snap == nil {
		return ChipPtr{}, ErrSensorChipName
	}
	chip, ok := snap.chipByName[name]
	if ok {
		return ChipPtr{rec: chip}, nil
	}
	return ChipPtr{}, ErrSensorChipName
}

type Feature struct {
	rec *featureRecord
}

// Name return the original name of a sensor.
func (feat Feature) Name() string {
	if feat.rec == nil {
		return ""
	}
	return feat.rec.name
}

// Label return the label of a sensor which is set by config file.
func (feat Feature) Label() string {
	if feat.rec == nil {
		return ""
	}
	return feat.rec.label
}

func (feat Feature) Type() LmSensorType {
	if feat.rec == nil {
		return Unhandled
	}
	return feat.rec.typ
}

func (feat Feature) GetValue(sub sf.SubFeature) (float64, error) {
	return feat.getValue(sub, 0)
}

func (feat Feature) getValue(sub sf.SubFeature, depth int) (float64, error) {
	if feat.rec == nil {
		return 0, sensorErr{sub: sub, cerr: int32(ErrSensorNoEntry)}
	}
	subrec := feat.subByType(sub)
	if subrec == nil {
		return 0, sensorErr{sub: sub, cerr: int32(ErrSensorNoEntry)}
	}
	if !subrec.readable {
		return 0, sensorErr{sub: sub, cerr: int32(ErrSensorAccessR)}
	}
	raw, err := os.ReadFile(subrec.path)
	if err != nil {
		return 0, sensorErr{sub: sub, cerr: int32(ioErrCode(err))}
	}
	val, err := strconv.ParseFloat(strings.TrimSpace(string(raw)), 64)
	if err != nil {
		return 0, sensorErr{sub: sub, cerr: int32(ErrSensorIO)}
	}
	val /= scalingFactor(sub)
	if subrec.computeMapped && feat.rec.compute != nil {
		val, err = feat.evalCompute(feat.rec.compute.fromProc, val, depth+1)
		if err != nil {
			return 0, sensorErr{sub: sub, cerr: int32(sensorErrCode(err))}
		}
	}
	return val, nil
}

func (feat Feature) SetValue(sub sf.SubFeature, val float64) error {
	if feat.rec == nil {
		return setSensorErr{sensorErr{sub: sub, cerr: int32(ErrSensorNoEntry)}}
	}
	if setVal, ok, err := feat.applySetRule(sub); err != nil {
		return setSensorErr{sensorErr{sub: sub, cerr: int32(sensorErrCode(err))}}
	} else if ok {
		val = setVal
	}
	subrec := feat.subByType(sub)
	if subrec == nil {
		return setSensorErr{sensorErr{sub: sub, cerr: int32(ErrSensorNoEntry)}}
	}
	if !subrec.writable {
		return setSensorErr{sensorErr{sub: sub, cerr: int32(ErrSensorAccessW)}}
	}
	if subrec.computeMapped && feat.rec.compute != nil {
		var err error
		val, err = feat.evalCompute(feat.rec.compute.toProc, val, 1)
		if err != nil {
			return setSensorErr{sensorErr{sub: sub, cerr: int32(sensorErrCode(err))}}
		}
	}
	raw := math.Round(val * scalingFactor(sub))
	if err := os.WriteFile(subrec.path, []byte(strconv.FormatInt(int64(raw), 10)), 0); err != nil {
		return setSensorErr{sensorErr{sub: sub, cerr: int32(ioWriteErrCode(err))}}
	}
	return nil
}

func (feat Feature) applySetRule(sub sf.SubFeature) (float64, bool, error) {
	if feat.rec == nil || feat.rec.sets == nil {
		return 0, false, nil
	}
	e, ok := feat.rec.sets[sub]
	if !ok {
		return 0, false, nil
	}
	v, err := feat.evalCompute(e, 0, 1)
	if err != nil {
		return 0, false, err
	}
	return v, true, nil
}

func (feat Feature) FirstValue() (sub sf.SubFeature, val float64, err error) {
	if feat.rec == nil || len(feat.rec.subs) == 0 {
		err = sf.UNKNOWN
		return
	}
	sub = feat.rec.subs[0].typ
	val, err = feat.GetValue(sub)
	return
}

// SubFeatures is an iterator for range over all subfeatures without reading its value.
func (feat Feature) SubFeatures(yield func(sf.SubFeature) bool) {
	if feat.rec == nil {
		return
	}
	for _, subrec := range feat.rec.subs {
		if !yield(subrec.typ) {
			return
		}
	}
}

// Values is an iterator for range over all subfeatures and its value.
func (feat Feature) Values(yield func(sf.SubFeature, float64) bool) {
	if feat.rec == nil {
		return
	}
	for _, subrec := range feat.rec.subs {
		val, err := feat.GetValue(subrec.typ)
		if err != nil {
			continue
		}
		if !yield(subrec.typ, val) {
			return
		}
	}
}

// Sensor read sensor data into a [Sensor] interface.
func (feat Feature) Sensor() (reading Sensor, err error) {
	base := baseSensor{Name: feat.Label()}
	_, base.Value, err = feat.FirstValue()
	if err != nil {
		return
	}
	switch feat.Type() {
	case Temperature:
		ts := &TempSensor{base, Unknown}
		reading = ts
		value, err := feat.GetValue(sf.TEMP_TYPE)
		if err == nil {
			ts.TempType = LmTempType(value)
		}
	case Voltage:
		reading = &VoltageSensor{base}
	case Fan:
		reading = &FanSensor{base}
	case Current:
		reading = &CurrentSensor{base}
	case Intrusion:
		is := &IntrusionSensor{base.Name, false, base.Value != 0}
		value, _ := feat.GetValue(sf.INTRUSION_BEEP)
		is.Beep = value != 0
		reading = is
	default:
		reading = &UnimplementedSensor{feat}
	}
	return
}

func (feat Feature) subByType(sub sf.SubFeature) *subfeatureRecord {
	if feat.rec == nil {
		return nil
	}
	for _, subrec := range feat.rec.subs {
		if subrec.typ == sub {
			return subrec
		}
	}
	return nil
}

func (feat Feature) evalCompute(e expr, source float64, depth int) (float64, error) {
	if e == nil {
		return source, nil
	}
	if depth >= 8 {
		return 0, ErrSensorRecursion
	}
	return e.eval(func(name string, _ int) (float64, error) {
		subrec := feat.subByName(name)
		if subrec == nil {
			return 0, ErrSensorNoEntry
		}
		return feat.getValue(subrec.typ, depth+1)
	}, source)
}

func (feat Feature) subByName(name string) *subfeatureRecord {
	if feat.rec == nil {
		return nil
	}
	for _, subrec := range feat.rec.subs {
		if subrec.name == name {
			return subrec
		}
	}
	return nil
}

func currentSnapshot() *snapshot {
	stateMu.RLock()
	defer stateMu.RUnlock()
	return state
}

func buildSnapshot() (*snapshot, error) {
	if err := checkSysfs(); err != nil {
		return nil, err
	}
	adapters := discoverAdapters()
	cfg, err := loadConfig(adapters)
	if err != nil {
		return nil, err
	}
	chips, err := discoverChips(adapters, cfg)
	if err != nil {
		return nil, err
	}
	snap := &snapshot{
		chips:      chips,
		chipByName: make(map[string]*chipRecord, len(chips)),
		adapters:   adapters,
	}
	for _, chip := range chips {
		snap.chipByName[chip.name] = chip
	}
	return snap, nil
}

func checkSysfs() error {
	var st unix.Statfs_t
	path := sysfsRoot
	if path == "" {
		path = "/sys"
	}
	if err := statfsFunc(path, &st); err != nil {
		return ErrSensorKernel
	}
	if uint64(st.Type) != 0x62656572 {
		return ErrSensorKernel
	}
	return nil
}

func discoverAdapters() map[int]string {
	adapters := make(map[int]string)
	for _, root := range []string{
		filepath.Join(sysfsRoot, "class", "i2c-adapter"),
		filepath.Join(sysfsRoot, "bus", "i2c", "devices"),
	} {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			name := entry.Name()
			if !strings.HasPrefix(name, "i2c-") {
				continue
			}
			nr, err := strconv.Atoi(strings.TrimPrefix(name, "i2c-"))
			if err != nil || nr == 9191 {
				continue
			}
			base := filepath.Join(root, name)
			for _, candidate := range []string{"name", filepath.Join("device", "name")} {
				raw, err := os.ReadFile(filepath.Join(base, candidate))
				if err == nil {
					adapters[nr] = strings.TrimSuffix(string(raw), "\n")
					break
				}
			}
		}
	}
	return adapters
}

func discoverChips(adapters map[int]string, cfg configDB) ([]*chipRecord, error) {
	candidates, err := discoverChipCandidates()
	if err != nil {
		return nil, err
	}
	var chips []*chipRecord
	for _, candidate := range candidates {
		chip, err := discoverChip(candidate, adapters, cfg)
		if err != nil || chip == nil {
			continue
		}
		chips = append(chips, chip)
	}
	slices.SortFunc(chips, func(a, b *chipRecord) int {
		return cmp.Compare(a.name, b.name)
	})
	return chips, nil
}

func discoverChipCandidates() ([]string, error) {
	var candidates []string
	seen := map[string]struct{}{}

	add := func(path string) {
		path = filepath.Clean(path)
		if _, ok := seen[path]; ok {
			return
		}
		seen[path] = struct{}{}
		candidates = append(candidates, path)
	}

	classRoot := filepath.Join(sysfsRoot, "class", "hwmon")
	entries, err := os.ReadDir(classRoot)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, ErrSensorKernel
		}
	} else {
		for _, entry := range entries {
			if entry.Name() == "" {
				continue
			}
			add(filepath.Join(classRoot, entry.Name()))
		}
	}

	i2cRoot := filepath.Join(sysfsRoot, "bus", "i2c", "devices")
	entries, err = os.ReadDir(i2cRoot)
	if err == nil {
		for _, entry := range entries {
			if entry.Name() == "" {
				continue
			}
			base := filepath.Join(i2cRoot, entry.Name())
			hwmonRoot := filepath.Join(base, "hwmon")
			hwmonEntries, err := os.ReadDir(hwmonRoot)
			if err != nil {
				continue
			}
			for _, hwmonEntry := range hwmonEntries {
				if hwmonEntry.Name() == "" {
					continue
				}
				add(filepath.Join(hwmonRoot, hwmonEntry.Name()))
			}
		}
	}

	return candidates, nil
}

func discoverChip(hwmonPath string, adapters map[int]string, cfg configDB) (*chipRecord, error) {
	rawName, err := os.ReadFile(filepath.Join(hwmonPath, "name"))
	if err != nil {
		return nil, nil
	}
	prefix := strings.TrimSuffix(string(rawName), "\n")
	deviceLink := filepath.Join(hwmonPath, "device")
	devicePath, err := filepath.EvalSymlinks(deviceLink)
	hasDevice := err == nil

	btype, busNr, addr, adapter := classifyDevice(devicePath, adapters, hasDevice)
	path := hwmonPath
	attrDir := hwmonPath
	features, ok := scanFeatures(attrDir)
	if !ok && hasDevice {
		attrDir = devicePath
		features, ok = scanFeatures(attrDir)
	}
	if !ok {
		return nil, nil
	}
	path = hwmonPath

	chip := &chipRecord{
		prefix:   prefix,
		path:     path,
		busType:  btype,
		busNr:    busNr,
		addr:     addr,
		adapter:  adapter,
		features: features,
	}
	chip.name = chipPublicName(chip)
	for _, feature := range chip.features {
		feature.chip = chip
	}
	applyConfig(chip, cfg)
	return chip, nil
}

func chipPublicName(chip *chipRecord) string {
	addrFmt := "%x"
	switch chip.busType {
	case bus.ISA, bus.PCI:
		addrFmt = "%04x"
	case bus.I2C:
		addrFmt = "%02x"
	}
	return chip.prefix + "-" + chipBusString(chip.busType, chip.busNr) + "-" + fmt.Sprintf(addrFmt, chip.addr)
}

func chipBusString(t bus.Type, nr int) string {
	switch t {
	case bus.I2C:
		return "i2c-" + strconv.Itoa(nr)
	case bus.SPI:
		return "spi-" + strconv.Itoa(nr)
	case bus.HID:
		return "hid-" + strconv.Itoa(nr)
	case bus.SCSI:
		return "scsi-" + strconv.Itoa(nr)
	default:
		return strings.ToLower(t.String())
	}
}

func classifyDevice(devicePath string, adapters map[int]string, hasDevice bool) (bus.Type, int, int, string) {
	if !hasDevice {
		return bus.VIRTUAL, 0, 0, fallbackAdapter(bus.VIRTUAL, "")
	}
	base := filepath.Base(devicePath)
	lowerPath := strings.ToLower(devicePath)
	if i := strings.Index(base, "-"); i > 0 {
		busNr, err1 := strconv.Atoi(base[:i])
		addr, err2 := strconv.ParseInt(base[i+1:], 16, 64)
		if err1 == nil && err2 == nil {
			adapter := adapters[busNr]
			if busNr == 9191 || strings.HasPrefix(adapter, "ISA ") {
				return bus.ISA, 0, int(addr), fallbackAdapter(bus.ISA, adapter)
			}
			return bus.I2C, busNr, int(addr), fallbackAdapter(bus.I2C, adapter)
		}
	}
	if after, ok := strings.CutPrefix(base, "spi"); ok {
		if parts := strings.Split(after, "."); len(parts) == 2 {
			busNr, err1 := strconv.Atoi(parts[0])
			addr, err2 := strconv.Atoi(parts[1])
			if err1 == nil && err2 == nil {
				return bus.SPI, busNr, addr, fallbackAdapter(bus.SPI, "")
			}
		}
	}
	if parts := strings.Split(base, ":"); len(parts) == 4 && strings.Contains(parts[0], "") && strings.Contains(parts[2], ".") == false {
		host, err1 := strconv.Atoi(parts[0])
		channel, err2 := strconv.Atoi(parts[1])
		target, err3 := strconv.Atoi(parts[2])
		lun, err4 := strconv.ParseInt(parts[3], 16, 64)
		if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
			return bus.SCSI, host, (channel << 8) + (target << 4) + int(lun), fallbackAdapter(bus.SCSI, "")
		}
	}
	if parts := strings.Split(base, ":"); len(parts) == 3 {
		sub := strings.SplitN(parts[2], ".", 2)
		if len(sub) == 2 {
			domain, err1 := strconv.ParseInt(parts[0], 16, 64)
			b, err2 := strconv.ParseInt(parts[1], 16, 64)
			slot, err3 := strconv.ParseInt(sub[0], 16, 64)
			fn, err4 := strconv.ParseInt(sub[1], 16, 64)
			if err1 == nil && err2 == nil && err3 == nil && err4 == nil {
				addr := int((domain << 16) + (b << 8) + (slot << 3) + fn)
				return bus.PCI, 0, addr, fallbackAdapter(bus.PCI, "")
			}
		}
	}
	if idx := strings.LastIndex(base, ":"); idx >= 0 {
		addr, err := strconv.Atoi(base[idx+1:])
		if err == nil && strings.Contains(lowerPath, "mdio_bus") {
			return bus.MDIO, 0, addr, fallbackAdapter(bus.MDIO, "")
		}
	}
	if strings.Contains(lowerPath, string(filepath.Separator)+"hid"+string(filepath.Separator)) ||
		strings.Contains(lowerPath, string(filepath.Separator)+"hidraw"+string(filepath.Separator)) {
		hidBase := base
		for _, part := range strings.Split(devicePath, string(filepath.Separator)) {
			if parts := strings.Split(part, ":"); len(parts) == 3 && strings.Contains(parts[2], ".") {
				hidBase = part
			}
		}
		if parts := strings.Split(hidBase, ":"); len(parts) == 3 && strings.Contains(parts[2], ".") {
			last := strings.SplitN(parts[2], ".", 2)
			busNr, err1 := strconv.ParseInt(parts[0], 16, 64)
			id, err2 := strconv.ParseInt(last[1], 16, 64)
			if err1 == nil && err2 == nil {
				return bus.HID, int(busNr), int(id), fallbackAdapter(bus.HID, "")
			}
		}
	}
	if strings.Contains(lowerPath, string(filepath.Separator)+"acpi"+string(filepath.Separator)) {
		return bus.ACPI, 0, 0, fallbackAdapter(bus.ACPI, "")
	}
	if strings.Contains(lowerPath, string(filepath.Separator)+"platform"+string(filepath.Separator)) ||
		strings.Contains(lowerPath, string(filepath.Separator)+"of_platform"+string(filepath.Separator)) {
		addr := 0
		if idx := strings.LastIndexAny(base, ".:"); idx >= 0 && idx+1 < len(base) {
			if n, err := strconv.Atoi(base[idx+1:]); err == nil {
				addr = n
			}
		}
		return bus.ISA, 0, addr, fallbackAdapter(bus.ISA, "")
	}
	return bus.VIRTUAL, 0, 0, fallbackAdapter(bus.VIRTUAL, "")
}

func fallbackAdapter(t bus.Type, resolved string) string {
	if resolved != "" {
		return resolved
	}
	switch t {
	case bus.ISA:
		return "ISA adapter"
	case bus.PCI:
		return "PCI adapter"
	case bus.SPI:
		return "SPI adapter"
	case bus.ACPI:
		return "ACPI interface"
	case bus.HID:
		return "HID adapter"
	case bus.MDIO:
		return "MDIO adapter"
	case bus.SCSI:
		return "SCSI adapter"
	case bus.I2C:
		return "I2C adapter"
	default:
		return "Virtual device"
	}
}

type featureGroup struct {
	name string
	typ  LmSensorType
	seq  int
	subs []*subfeatureRecord
}

func scanFeatures(dir string) ([]*featureRecord, bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	groups := map[string]*featureGroup{}
	found := false
	nextSeq := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		name := entry.Name()
		parsed, ok := parseSysfsAttribute(name)
		if !ok {
			continue
		}
		found = true
		group := groups[parsed.feature]
		if group == nil {
			group = &featureGroup{name: parsed.feature, typ: parsed.featureType, seq: nextSeq}
			nextSeq++
			groups[parsed.feature] = group
		}
		group.subs = append(group.subs, &subfeatureRecord{
			name:          name,
			typ:           parsed.sub,
			path:          filepath.Join(dir, name),
			readable:      info.Mode().Perm()&0400 != 0,
			writable:      info.Mode().Perm()&0200 != 0,
			computeMapped: parsed.computeMapped,
		})
	}
	if !found {
		return nil, false
	}
	features := make([]*featureRecord, 0, len(groups))
	for _, group := range groups {
		slices.SortFunc(group.subs, func(a, b *subfeatureRecord) int {
			return cmp.Compare(a.typ, b.typ)
		})
		label := group.name
		if raw, err := os.ReadFile(filepath.Join(dir, group.name+"_label")); err == nil {
			label = strings.TrimSuffix(string(raw), "\n")
		}
		features = append(features, &featureRecord{
			name:  group.name,
			label: label,
			order: group.seq,
			typ:   group.typ,
			sets:  map[sf.SubFeature]expr{},
			subs:  group.subs,
		})
		for _, sub := range group.subs {
			sub.feature = features[len(features)-1]
		}
	}
	slices.SortFunc(features, func(a, b *featureRecord) int {
		if c := cmp.Compare(a.subs[0].typ, b.subs[0].typ); c != 0 {
			return c
		}
		return cmp.Compare(a.order, b.order)
	})
	return features, true
}

type parsedAttr struct {
	feature       string
	featureType   LmSensorType
	sub           sf.SubFeature
	computeMapped bool
}

func parseSysfsAttribute(name string) (parsedAttr, bool) {
	if name == "beep_enable" {
		return parsedAttr{feature: name, featureType: BeepEnable, sub: sf.BEEP_ENABLE}, true
	}
	stem := name
	if idx := strings.IndexByte(stem, '_'); idx < 0 {
		return parsedAttr{}, false
	}
	left, suffix, _ := strings.Cut(stem, "_")
	for _, family := range attrFamilies {
		if !strings.HasPrefix(left, family.prefix) {
			continue
		}
		channelText := strings.TrimPrefix(left, family.prefix)
		if channelText == "" {
			continue
		}
		channel, err := strconv.Atoi(channelText)
		if err != nil || channel < 0 || channel > 1024 {
			continue
		}
		if family.subtractOne {
			channel--
			if channel < 0 {
				continue
			}
		}
		sub, ok := family.suffixes[suffix]
		if !ok {
			continue
		}
		featureName := left
		if family.prefix == "cpu" && suffix == "vid" {
			featureName = stem
		}
		return parsedAttr{
			feature:       featureName,
			featureType:   family.typ,
			sub:           sub,
			computeMapped: isComputeMapped(sub),
		}, true
	}
	return parsedAttr{}, false
}

type attrFamily struct {
	prefix      string
	typ         LmSensorType
	subtractOne bool
	suffixes    map[string]sf.SubFeature
}

var attrFamilies = []attrFamily{
	{prefix: "in", typ: Voltage, suffixes: map[string]sf.SubFeature{
		"input": sf.IN_INPUT, "min": sf.IN_MIN, "max": sf.IN_MAX, "lcrit": sf.IN_LCRIT, "crit": sf.IN_CRIT,
		"average": sf.IN_AVERAGE, "lowest": sf.IN_LOWEST, "highest": sf.IN_HIGHEST, "alarm": sf.IN_ALARM,
		"min_alarm": sf.IN_MIN_ALARM, "max_alarm": sf.IN_MAX_ALARM, "beep": sf.IN_BEEP,
		"lcrit_alarm": sf.IN_LCRIT_ALARM, "crit_alarm": sf.IN_CRIT_ALARM,
	}},
	{prefix: "fan", typ: Fan, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"input": sf.FAN_INPUT, "min": sf.FAN_MIN, "max": sf.FAN_MAX, "alarm": sf.FAN_ALARM, "fault": sf.FAN_FAULT,
		"div": sf.FAN_DIV, "beep": sf.FAN_BEEP, "pulses": sf.FAN_PULSES, "min_alarm": sf.FAN_MIN_ALARM, "max_alarm": sf.FAN_MAX_ALARM,
	}},
	{prefix: "temp", typ: Temperature, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"input": sf.TEMP_INPUT, "max": sf.TEMP_MAX, "max_hyst": sf.TEMP_MAX_HYST, "min": sf.TEMP_MIN, "crit": sf.TEMP_CRIT,
		"crit_hyst": sf.TEMP_CRIT_HYST, "lcrit": sf.TEMP_LCRIT, "emergency": sf.TEMP_EMERGENCY,
		"emergency_hyst": sf.TEMP_EMERGENCY_HYST, "lowest": sf.TEMP_LOWEST, "highest": sf.TEMP_HIGHEST,
		"min_hyst": sf.TEMP_MIN_HYST, "lcrit_hyst": sf.TEMP_LCRIT_HYST, "alarm": sf.TEMP_ALARM,
		"max_alarm": sf.TEMP_MAX_ALARM, "min_alarm": sf.TEMP_MIN_ALARM, "crit_alarm": sf.TEMP_CRIT_ALARM,
		"fault": sf.TEMP_FAULT, "type": sf.TEMP_TYPE, "offset": sf.TEMP_OFFSET, "beep": sf.TEMP_BEEP,
		"emergency_alarm": sf.TEMP_EMERGENCY_ALARM, "lcrit_alarm": sf.TEMP_LCRIT_ALARM,
	}},
	{prefix: "power", typ: Power, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"average": sf.POWER_AVERAGE, "average_highest": sf.POWER_AVERAGE_HIGHEST, "average_lowest": sf.POWER_AVERAGE_LOWEST,
		"input": sf.POWER_INPUT, "input_highest": sf.POWER_INPUT_HIGHEST, "input_lowest": sf.POWER_INPUT_LOWEST,
		"cap": sf.POWER_CAP, "cap_hyst": sf.POWER_CAP_HYST, "max": sf.POWER_MAX, "crit": sf.POWER_CRIT,
		"min": sf.POWER_MIN, "lcrit": sf.POWER_LCRIT, "average_interval": sf.POWER_AVERAGE_INTERVAL,
		"alarm": sf.POWER_ALARM, "cap_alarm": sf.POWER_CAP_ALARM, "max_alarm": sf.POWER_MAX_ALARM,
		"crit_alarm": sf.POWER_CRIT_ALARM, "min_alarm": sf.POWER_MIN_ALARM, "lcrit_alarm": sf.POWER_LCRIT_ALARM,
	}},
	{prefix: "energy", typ: Energy, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"input": sf.ENERGY_INPUT,
	}},
	{prefix: "curr", typ: Current, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"input": sf.CURR_INPUT, "min": sf.CURR_MIN, "max": sf.CURR_MAX, "lcrit": sf.CURR_LCRIT, "crit": sf.CURR_CRIT,
		"average": sf.CURR_AVERAGE, "lowest": sf.CURR_LOWEST, "highest": sf.CURR_HIGHEST, "alarm": sf.CURR_ALARM,
		"min_alarm": sf.CURR_MIN_ALARM, "max_alarm": sf.CURR_MAX_ALARM, "beep": sf.CURR_BEEP,
		"lcrit_alarm": sf.CURR_LCRIT_ALARM, "crit_alarm": sf.CURR_CRIT_ALARM,
	}},
	{prefix: "humidity", typ: Humidity, subtractOne: true, suffixes: map[string]sf.SubFeature{
		"input": sf.HUMIDITY_INPUT,
	}},
	{prefix: "cpu", typ: VID, suffixes: map[string]sf.SubFeature{
		"vid": sf.VID,
	}},
	{prefix: "intrusion", typ: Intrusion, suffixes: map[string]sf.SubFeature{
		"alarm": sf.INTRUSION_ALARM, "beep": sf.INTRUSION_BEEP,
	}},
}

func isComputeMapped(sub sf.SubFeature) bool {
	switch sub {
	case sf.IN_ALARM, sf.IN_MIN_ALARM, sf.IN_MAX_ALARM, sf.IN_BEEP, sf.IN_LCRIT_ALARM, sf.IN_CRIT_ALARM,
		sf.FAN_ALARM, sf.FAN_FAULT, sf.FAN_BEEP, sf.FAN_MIN_ALARM, sf.FAN_MAX_ALARM,
		sf.TEMP_ALARM, sf.TEMP_MAX_ALARM, sf.TEMP_MIN_ALARM, sf.TEMP_CRIT_ALARM, sf.TEMP_FAULT, sf.TEMP_TYPE, sf.TEMP_BEEP, sf.TEMP_EMERGENCY_ALARM, sf.TEMP_LCRIT_ALARM,
		sf.POWER_ALARM, sf.POWER_CAP_ALARM, sf.POWER_MAX_ALARM, sf.POWER_CRIT_ALARM, sf.POWER_MIN_ALARM, sf.POWER_LCRIT_ALARM,
		sf.CURR_ALARM, sf.CURR_MIN_ALARM, sf.CURR_MAX_ALARM, sf.CURR_BEEP, sf.CURR_LCRIT_ALARM, sf.CURR_CRIT_ALARM,
		sf.INTRUSION_ALARM, sf.INTRUSION_BEEP, sf.BEEP_ENABLE:
		return false
	default:
		return sub < sf.VID
	}
}

func scalingFactor(sub sf.SubFeature) float64 {
	switch sub {
	case sf.IN_INPUT, sf.TEMP_INPUT, sf.CURR_INPUT, sf.HUMIDITY_INPUT, sf.POWER_AVERAGE_INTERVAL, sf.VID, sf.TEMP_OFFSET:
		return 1000
	case sf.POWER_AVERAGE, sf.ENERGY_INPUT:
		return 1000000
	default:
		return 1
	}
}

func sensorErrCode(err error) SensorErrCode {
	var code SensorErrCode
	if errors.As(err, &code) {
		return code
	}
	return ErrSensorIO
}

func ioErrCode(err error) SensorErrCode {
	if errors.Is(err, fs.ErrPermission) {
		return ErrSensorAccessR
	}
	if errors.Is(err, fs.ErrNotExist) {
		return ErrSensorNoEntry
	}
	return ErrSensorIO
}

func ioWriteErrCode(err error) SensorErrCode {
	if errors.Is(err, fs.ErrPermission) {
		return ErrSensorAccessW
	}
	if errors.Is(err, fs.ErrNotExist) {
		return ErrSensorNoEntry
	}
	return ErrSensorIO
}

func applyConfig(chip *chipRecord, cfg configDB) {
	for i := len(cfg.chipBlocks) - 1; i >= 0; i-- {
		block := cfg.chipBlocks[i]
		if !blockMatches(block, chip) {
			continue
		}
		for _, rule := range block.ignores {
			if feat := chip.featureByName(rule.feature); feat != nil && !feat.ignored {
				feat.ignored = true
			}
		}
		for _, rule := range block.labels {
			if feat := chip.featureByName(rule.feature); feat != nil && !feat.labeled {
				feat.label = rule.value
				feat.labeled = true
			}
		}
		for _, rule := range block.computes {
			if feat := chip.featureByName(rule.feature); feat != nil && feat.compute == nil {
				feat.compute = &computeRule{fromProc: rule.fromProc, toProc: rule.toProc}
			}
		}
		for _, rule := range block.sets {
			featureName, sub, ok := parseRuleSubfeatureName(rule.subfeature)
			if !ok {
				continue
			}
			if feat := chip.featureByName(featureName); feat != nil {
				if feat.sets == nil {
					feat.sets = map[sf.SubFeature]expr{}
				}
				if _, exists := feat.sets[sub]; !exists {
					feat.sets[sub] = rule.value
				}
			}
		}
	}
}

func (chip *chipRecord) featureByName(name string) *featureRecord {
	for _, feature := range chip.features {
		if feature.name == name {
			return feature
		}
	}
	return nil
}

func blockMatches(block configChipBlock, chip *chipRecord) bool {
	for _, pat := range block.patterns {
		if patternMatches(pat, chip) {
			return true
		}
	}
	return false
}

func patternMatches(p chipPattern, chip *chipRecord) bool {
	if !p.prefixAny && p.prefix != chip.prefix {
		return false
	}
	if !p.busTypeAny && p.busType != chip.busType {
		return false
	}
	if !p.busNrAny && p.busNr != chip.busNr {
		return false
	}
	if !p.addrAny && p.addr != chip.addr {
		return false
	}
	return true
}

func loadConfig(adapters map[int]string) (configDB, error) {
	cfg := configDB{busDecls: map[string]string{}}
	files := configFiles()
	for _, path := range files {
		data, err := os.ReadFile(path)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return configDB{}, ErrSensorParse
		}
		if err := parseConfigFile(path, string(data), &cfg, adapters); err != nil {
			return configDB{}, err
		}
	}
	return cfg, nil
}

func configFiles() []string {
	var files []string
	if _, err := os.Stat(defaultConfigFile); err == nil {
		files = append(files, defaultConfigFile)
	} else if _, err := os.Stat(altConfigFile); err == nil {
		files = append(files, altConfigFile)
	}
	entries, err := os.ReadDir(configDir)
	if err == nil {
		var names []string
		for _, entry := range entries {
			if entry.Name() == "" || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			info, err := entry.Info()
			if err == nil && info.Mode().IsRegular() {
				names = append(names, filepath.Join(configDir, entry.Name()))
			}
		}
		slices.Sort(names)
		files = append(files, names...)
	}
	return files
}

func parseConfigFile(_ string, content string, cfg *configDB, adapters map[int]string) error {
	var current *configChipBlock
	lines := logicalLines(content)
	for _, line := range lines {
		line = stripComment(line)
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		fields, err := splitFields(line)
		if err != nil || len(fields) == 0 {
			return ErrSensorParse
		}
		switch fields[0] {
		case "bus":
			if len(fields) != 3 {
				return ErrSensorBusName
			}
			if _, err := parseBusDeclID(fields[1]); err != nil {
				return err
			}
			cfg.busDecls[fields[1]] = fields[2]
		case "chip":
			if len(fields) < 2 {
				return ErrSensorParse
			}
			block := configChipBlock{}
			for _, name := range fields[1:] {
				pat, err := parseChipPattern(name, true)
				if err != nil {
					return err
				}
				if pat.configBusID != "" {
					adapter, ok := cfg.busDecls[pat.configBusID]
					if !ok {
						return ErrSensorParse
					}
					pat.busNrAny = false
					pat.busNr = resolveAdapterNumber(adapters, adapter)
				}
				block.patterns = append(block.patterns, pat)
			}
			cfg.chipBlocks = append(cfg.chipBlocks, block)
			current = &cfg.chipBlocks[len(cfg.chipBlocks)-1]
		case "label":
			if current == nil || len(fields) != 3 {
				return ErrSensorParse
			}
			current.labels = append(current.labels, labelRule{feature: fields[1], value: fields[2]})
		case "ignore":
			if current == nil || len(fields) != 2 {
				return ErrSensorParse
			}
			current.ignores = append(current.ignores, ignoreRule{feature: fields[1]})
		case "compute":
			if current == nil {
				return ErrSensorParse
			}
			rest := strings.TrimSpace(strings.TrimPrefix(line, "compute"))
			feature, tail, ok := strings.Cut(rest, " ")
			if !ok {
				return ErrSensorParse
			}
			left, right, ok := splitComputeExprs(strings.TrimSpace(tail))
			if !ok {
				return ErrSensorParse
			}
			from, err := parseExpr(left)
			if err != nil {
				return err
			}
			to, err := parseExpr(right)
			if err != nil {
				return err
			}
			current.computes = append(current.computes, computeRuleDecl{feature: feature, fromProc: from, toProc: to})
		case "set":
			if current == nil || len(fields) < 3 {
				return ErrSensorParse
			}
			rest := strings.TrimSpace(strings.TrimPrefix(line, "set"))
			name, tail, ok := strings.Cut(rest, " ")
			if !ok {
				return ErrSensorParse
			}
			value, err := parseExpr(strings.TrimSpace(tail))
			if err != nil {
				return err
			}
			current.sets = append(current.sets, setRuleDecl{subfeature: name, value: value})
		default:
			return ErrSensorParse
		}
	}
	return nil
}

func resolveAdapterNumber(adapters map[int]string, name string) int {
	for nr, adapter := range adapters {
		if adapter == name {
			return nr
		}
	}
	return -1
}

func logicalLines(content string) []string {
	var lines []string
	var current strings.Builder
	for line := range strings.SplitSeq(content, "\n") {
		if before, ok := strings.CutSuffix(line, "\\"); ok {
			current.WriteString(before)
			continue
		}
		current.WriteString(line)
		lines = append(lines, current.String())
		current.Reset()
	}
	if current.Len() != 0 {
		lines = append(lines, current.String())
	}
	return lines
}

func stripComment(s string) string {
	inQuote := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			i++
		case '"':
			inQuote = !inQuote
		case '#':
			if !inQuote {
				return s[:i]
			}
		}
	}
	return s
}

func splitFields(s string) ([]string, error) {
	var fields []string
	for len(strings.TrimSpace(s)) > 0 {
		s = strings.TrimLeft(s, " \t\r")
		if s == "" {
			break
		}
		if s[0] == '"' {
			token, rest, err := readQuoted(s)
			if err != nil {
				return nil, err
			}
			fields = append(fields, token)
			s = rest
			continue
		}
		i := 0
		for i < len(s) && !strings.ContainsRune(" \t\r", rune(s[i])) {
			i++
		}
		fields = append(fields, s[:i])
		s = s[i:]
	}
	return fields, nil
}

func readQuoted(s string) (string, string, error) {
	var b strings.Builder
	i := 1
	for i < len(s) {
		switch s[i] {
		case '"':
			if i+1 < len(s) && !strings.ContainsRune(" \t\r", rune(s[i+1])) {
				return "", "", ErrSensorParse
			}
			return b.String(), s[i+1:], nil
		case '\\':
			i++
			if i >= len(s) {
				return "", "", ErrSensorParse
			}
			switch s[i] {
			case 'a':
				b.WriteByte('\a')
			case 'b':
				b.WriteByte('\b')
			case 'f':
				b.WriteByte('\f')
			case 'n':
				b.WriteByte('\n')
			case 'r':
				b.WriteByte('\r')
			case 't':
				b.WriteByte('\t')
			case 'v':
				b.WriteByte('\v')
			default:
				b.WriteByte(s[i])
			}
		case '\n':
			return "", "", ErrSensorParse
		default:
			b.WriteByte(s[i])
		}
		i++
	}
	return "", "", ErrSensorParse
}

func splitComputeExprs(s string) (string, string, bool) {
	depth := 0
	inQuote := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			inQuote = !inQuote
		case '(':
			if !inQuote {
				depth++
			}
		case ')':
			if !inQuote && depth > 0 {
				depth--
			}
		case ',':
			if !inQuote && depth == 0 {
				return strings.TrimSpace(s[:i]), strings.TrimSpace(s[i+1:]), true
			}
		}
	}
	return "", "", false
}

type exprParser struct {
	s string
	i int
}

func parseExpr(s string) (expr, error) {
	p := &exprParser{s: strings.TrimSpace(s)}
	e, err := p.parseAddSub()
	if err != nil {
		return nil, err
	}
	p.skipSpace()
	if p.i != len(p.s) {
		return nil, ErrSensorParse
	}
	return e, nil
}

func (p *exprParser) skipSpace() {
	for p.i < len(p.s) && strings.ContainsRune(" \t\r", rune(p.s[p.i])) {
		p.i++
	}
}

func (p *exprParser) parseAddSub() (expr, error) {
	left, err := p.parseMulDiv()
	if err != nil {
		return nil, err
	}
	for {
		p.skipSpace()
		if p.i >= len(p.s) || (p.s[p.i] != '+' && p.s[p.i] != '-') {
			return left, nil
		}
		op := p.s[p.i]
		p.i++
		right, err := p.parseMulDiv()
		if err != nil {
			return nil, err
		}
		left = binaryExpr{op: op, left: left, right: right}
	}
}

func (p *exprParser) parseMulDiv() (expr, error) {
	left, err := p.parseUnary()
	if err != nil {
		return nil, err
	}
	for {
		p.skipSpace()
		if p.i >= len(p.s) || (p.s[p.i] != '*' && p.s[p.i] != '/') {
			return left, nil
		}
		op := p.s[p.i]
		p.i++
		right, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		left = binaryExpr{op: op, left: left, right: right}
	}
}

func (p *exprParser) parseUnary() (expr, error) {
	p.skipSpace()
	if p.i < len(p.s) && (p.s[p.i] == '-' || p.s[p.i] == '^' || p.s[p.i] == '`') {
		op := p.s[p.i]
		p.i++
		x, err := p.parseUnary()
		if err != nil {
			return nil, err
		}
		return unaryExpr{op: op, x: x}, nil
	}
	return p.parsePrimary()
}

func (p *exprParser) parsePrimary() (expr, error) {
	p.skipSpace()
	if p.i >= len(p.s) {
		return nil, ErrSensorParse
	}
	switch p.s[p.i] {
	case '(':
		p.i++
		e, err := p.parseAddSub()
		if err != nil {
			return nil, err
		}
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != ')' {
			return nil, ErrSensorParse
		}
		p.i++
		return e, nil
	case '@':
		p.i++
		return srcExpr{}, nil
	case '.':
		return p.parseNumber()
	default:
		if isIdentStart(p.s[p.i]) {
			return p.parseIdentifier()
		}
		if (p.s[p.i] >= '0' && p.s[p.i] <= '9') || p.s[p.i] == '.' {
			return p.parseNumber()
		}
		return nil, ErrSensorParse
	}
}

func (p *exprParser) parseIdentifier() (expr, error) {
	start := p.i
	for p.i < len(p.s) && isIdentChar(p.s[p.i]) {
		p.i++
	}
	return varExpr(p.s[start:p.i]), nil
}

func isIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isIdentChar(b byte) bool {
	return isIdentStart(b) || (b >= '0' && b <= '9')
}

func (p *exprParser) parseNumber() (expr, error) {
	start := p.i
	seenDot := false
	for p.i < len(p.s) {
		c := p.s[p.i]
		if c >= '0' && c <= '9' {
			p.i++
			continue
		}
		if c == '.' && !seenDot {
			seenDot = true
			p.i++
			continue
		}
		break
	}
	token := p.s[start:p.i]
	if strings.HasSuffix(token, ".") || token == "." {
		return nil, ErrSensorParse
	}
	v, err := strconv.ParseFloat(token, 64)
	if err != nil {
		return nil, ErrSensorParse
	}
	return numExpr(v), nil
}

func parseChipPattern(name string, allowWildcards bool) (chipPattern, error) {
	var pat chipPattern
	if !allowWildcards && strings.Contains(name, "*") {
		return pat, ErrSensorWildcards
	}
	if strings.HasSuffix(name, "-*") && !strings.Contains(name[:len(name)-2], "-i2c-") &&
		!strings.Contains(name[:len(name)-2], "-spi-") &&
		!strings.Contains(name[:len(name)-2], "-hid-") &&
		!strings.Contains(name[:len(name)-2], "-scsi-") &&
		!strings.HasSuffix(name[:len(name)-2], "-isa") &&
		!strings.HasSuffix(name[:len(name)-2], "-pci") &&
		!strings.HasSuffix(name[:len(name)-2], "-virtual") &&
		!strings.HasSuffix(name[:len(name)-2], "-acpi") &&
		!strings.HasSuffix(name[:len(name)-2], "-mdio") {
		pat.prefix = strings.TrimSuffix(name, "-*")
		pat.addrAny = true
		pat.busTypeAny = true
		pat.busNrAny = true
		if pat.prefix == "*" {
			pat.prefixAny = true
		}
		return pat, nil
	}

	var prefix, busPart, addrPart string
	switch {
	case strings.Contains(name, "-i2c-"):
		prefix, busPart, addrPart = splitChipTriplet(name, "-i2c-")
		busPart = "i2c-" + busPart
	case strings.Contains(name, "-spi-"):
		prefix, busPart, addrPart = splitChipTriplet(name, "-spi-")
		busPart = "spi-" + busPart
	case strings.Contains(name, "-hid-"):
		prefix, busPart, addrPart = splitChipTriplet(name, "-hid-")
		busPart = "hid-" + busPart
	case strings.Contains(name, "-scsi-"):
		prefix, busPart, addrPart = splitChipTriplet(name, "-scsi-")
		busPart = "scsi-" + busPart
	default:
		for _, marker := range []string{"-isa-", "-pci-", "-virtual-", "-acpi-", "-mdio-"} {
			if strings.Contains(name, marker) {
				prefix, addrPart, _ = strings.Cut(name, marker)
				busPart = strings.Trim(marker, "-")
				break
			}
		}
	}
	if prefix == "" && busPart == "" && addrPart == "" {
		return pat, ErrSensorChipName
	}
	pat.prefix = prefix
	if pat.prefix == "*" {
		pat.prefixAny = true
	}

	parseAnyInt := func(s string, base int) (int, bool, error) {
		if s == "*" {
			return 0, true, nil
		}
		n, err := strconv.ParseInt(s, base, 64)
		return int(n), false, err
	}

	switch {
	case strings.HasPrefix(busPart, "i2c-"):
		pat.busType = bus.I2C
		busID := strings.TrimPrefix(busPart, "i2c-")
		if busID == "*" {
			pat.busNrAny = true
		} else if n, err := strconv.Atoi(busID); err == nil {
			pat.busNr = n
		} else {
			pat.configBusID = busPart
			pat.busNr = 0
		}
	case strings.HasPrefix(busPart, "spi-"):
		pat.busType = bus.SPI
		n, any, err := parseAnyInt(strings.TrimPrefix(busPart, "spi-"), 10)
		if err != nil {
			return pat, ErrSensorChipName
		}
		pat.busNr, pat.busNrAny = n, any
	case strings.HasPrefix(busPart, "hid-"):
		pat.busType = bus.HID
		n, any, err := parseAnyInt(strings.TrimPrefix(busPart, "hid-"), 10)
		if err != nil {
			return pat, ErrSensorChipName
		}
		pat.busNr, pat.busNrAny = n, any
	case strings.HasPrefix(busPart, "scsi-"):
		pat.busType = bus.SCSI
		n, any, err := parseAnyInt(strings.TrimPrefix(busPart, "scsi-"), 10)
		if err != nil {
			return pat, ErrSensorChipName
		}
		pat.busNr, pat.busNrAny = n, any
	case busPart == "isa":
		pat.busType = bus.ISA
	case busPart == "pci":
		pat.busType = bus.PCI
	case busPart == "virtual":
		pat.busType = bus.VIRTUAL
	case busPart == "acpi":
		pat.busType = bus.ACPI
	case busPart == "mdio":
		pat.busType = bus.MDIO
	case busPart == "*":
		pat.busTypeAny = true
	default:
		return pat, ErrSensorChipName
	}

	if addrPart == "*" {
		pat.addrAny = true
		return pat, nil
	}
	addr, err := strconv.ParseInt(addrPart, 16, 64)
	if err != nil {
		return pat, ErrSensorChipName
	}
	pat.addr = int(addr)
	return pat, nil
}

func splitChipTriplet(name string, marker string) (string, string, string) {
	left, rest, ok := strings.Cut(name, marker)
	if !ok {
		return "", "", ""
	}
	right, addr, ok := strings.Cut(rest, "-")
	if !ok {
		return "", "", ""
	}
	return left, right, addr
}

func parseBusDeclID(id string) (int, error) {
	if !strings.HasPrefix(id, "i2c-") {
		return 0, ErrSensorBusName
	}
	n, err := strconv.Atoi(strings.TrimPrefix(id, "i2c-"))
	if err != nil {
		return 0, ErrSensorBusName
	}
	return n, nil
}

func parseRuleSubfeatureName(name string) (string, sf.SubFeature, bool) {
	parsed, ok := parseSysfsAttribute(name)
	if !ok {
		return "", 0, false
	}
	return parsed.feature, parsed.sub, true
}
