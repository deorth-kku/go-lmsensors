package lmsensors

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/unix"

	"github.com/mt-inside/go-lmsensors/bus"
	sf "github.com/mt-inside/go-lmsensors/subfeature"
)

func TestParseSysfsAttributeKeepsStableSubfeatureValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		attr    string
		feature string
		sub     sf.SubFeature
	}{
		{name: "temp1_input", attr: "temp1_input", feature: "temp1", sub: sf.TEMP_INPUT},
		{name: "temp2_input", attr: "temp2_input", feature: "temp2", sub: sf.TEMP_INPUT},
		{name: "temp2_max", attr: "temp2_max", feature: "temp2", sub: sf.TEMP_MAX},
		{name: "fan1_input", attr: "fan1_input", feature: "fan1", sub: sf.FAN_INPUT},
		{name: "fan2_input", attr: "fan2_input", feature: "fan2", sub: sf.FAN_INPUT},
		{name: "cpu0_vid", attr: "cpu0_vid", feature: "cpu0_vid", sub: sf.VID},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseSysfsAttribute(tc.attr)
			if !ok {
				t.Fatalf("parseSysfsAttribute(%q) = !ok", tc.attr)
			}
			if got.feature != tc.feature {
				t.Fatalf("feature = %q, want %q", got.feature, tc.feature)
			}
			if got.sub != tc.sub {
				t.Fatalf("sub = %v, want %v", got.sub, tc.sub)
			}
		})
	}
}

func TestParseChipPatternSpecCases(t *testing.T) {
	t.Parallel()

	chip, err := parseChipPattern("nct6775-isa-0a20", false)
	if err != nil {
		t.Fatalf("parseChipPattern isa: %v", err)
	}
	if chip.prefix != "nct6775" || chip.busType != bus.ISA || chip.addr != 0x0a20 {
		t.Fatalf("unexpected isa parse: %+v", chip)
	}

	chip, err = parseChipPattern("tmp451-i2c-3-4c", false)
	if err != nil {
		t.Fatalf("parseChipPattern i2c: %v", err)
	}
	if chip.prefix != "tmp451" || chip.busType != bus.I2C || chip.busNr != 3 || chip.addr != 0x4c {
		t.Fatalf("unexpected i2c parse: %+v", chip)
	}

	chip, err = parseChipPattern("coretemp-*", true)
	if err != nil {
		t.Fatalf("parseChipPattern wildcard: %v", err)
	}
	if chip.prefix != "coretemp" || !chip.busTypeAny || !chip.busNrAny || !chip.addrAny {
		t.Fatalf("unexpected wildcard parse: %+v", chip)
	}

	_, err = parseChipPattern("coretemp-*", false)
	if !errors.Is(err, ErrSensorWildcards) {
		t.Fatalf("wildcard error = %v, want %v", err, ErrSensorWildcards)
	}
}

func TestClassifyDeviceCases(t *testing.T) {
	t.Parallel()

	adapters := map[int]string{3: "SMBus Adapter", 9191: "ISA adapter"}

	type want struct {
		typ     int
		busNr   int
		addr    int
		adapter string
	}
	cases := []struct {
		name   string
		path   string
		hasDev bool
		want   want
	}{
		{"virtual", "", false, want{typ: int(bus.VIRTUAL), busNr: 0, addr: 0, adapter: "Virtual device"}},
		{"i2c", "/sys/devices/pci0000:00/0000:00:1f.4/i2c-3/3-004c", true, want{typ: int(bus.I2C), busNr: 3, addr: 0x4c, adapter: "SMBus Adapter"}},
		{"isa_legacy", "/sys/devices/platform/nct6775.656/9191-0a20", true, want{typ: int(bus.ISA), busNr: 0, addr: 0x0a20, adapter: "ISA adapter"}},
		{"spi", "/sys/devices/pci0000:00/spi_master/spi1/spi1.0", true, want{typ: int(bus.SPI), busNr: 1, addr: 0, adapter: "SPI adapter"}},
		{"pci", "/sys/devices/pci0000:00/0000:65:00.3", true, want{typ: int(bus.PCI), busNr: 0, addr: (0x0000 << 16) + (0x65 << 8) + (0x00 << 3) + 0x3, adapter: "PCI adapter"}},
		{"hid", "/sys/devices/pci0000:00/0000:00:14.0/usb1/1-4/1-4:1.0/0003:046D:C52B.0001/hidraw/hidraw0", true, want{typ: int(bus.HID), busNr: 0x0003, addr: 0x0001, adapter: "HID adapter"}},
		{"acpi", "/sys/devices/LNXSYSTM:00/LNXSYBUS:00/acpi/ACPI0008:00", true, want{typ: int(bus.ACPI), busNr: 0, addr: 0, adapter: "ACPI interface"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			typ, busNr, addr, adapter := classifyDevice(tc.path, adapters, tc.hasDev)
			if int(typ) != tc.want.typ || busNr != tc.want.busNr || addr != tc.want.addr || adapter != tc.want.adapter {
				t.Fatalf("classifyDevice(%q) = (%v,%d,%x,%q), want (%v,%d,%x,%q)", tc.path, typ, busNr, addr, adapter, tc.want.typ, tc.want.busNr, tc.want.addr, tc.want.adapter)
			}
		})
	}
}

func TestConfigParsingStrictness(t *testing.T) {
	t.Parallel()

	cfg := configDB{busDecls: map[string]string{}}
	err := parseConfigFile("x", `bus foo adapter`, &cfg, nil)
	if !errors.Is(err, ErrSensorBusName) {
		t.Fatalf("bad bus id err = %v, want %v", err, ErrSensorBusName)
	}

	cfg = configDB{busDecls: map[string]string{}}
	err = parseConfigFile("x", `chip "a-*"
label temp1 "a""b"
`, &cfg, nil)
	if !errors.Is(err, ErrSensorParse) {
		t.Fatalf("adjacent quoted strings err = %v, want %v", err, ErrSensorParse)
	}
}

func TestFixtureDiscoveryConfigAndCompute(t *testing.T) {
	root := t.TempDir()
	restore := withTestRoots(t, root)
	defer restore()

	mustMkdirAll(t, filepath.Join(root, "class", "hwmon"))
	mustMkdirAll(t, filepath.Join(root, "class", "i2c-adapter", "i2c-7"))
	mustWriteFile(t, filepath.Join(root, "class", "i2c-adapter", "i2c-7", "name"), "Fixture Adapter\n", 0o644)

	hwmon0 := filepath.Join(root, "class", "hwmon", "hwmon0")
	device0 := filepath.Join(root, "devices", "pci0000:00", "0000:00:1f.4", "i2c-7", "7-0048")
	mustMkdirAll(t, hwmon0)
	mustMkdirAll(t, device0)
	mustWriteFile(t, filepath.Join(hwmon0, "name"), "tmp451\n", 0o644)
	mustSymlink(t, device0, filepath.Join(hwmon0, "device"))
	mustWriteFile(t, filepath.Join(hwmon0, "temp1_input"), "42000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "temp1_label"), "Board Temp\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "temp1_max"), "55000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "temp1_type"), "4\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "in0_input"), "1200\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "in0_min"), "1000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "power1_average"), "1000000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "power1_cap"), "5000000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "humidity1_input"), "41000\n", 0o644)
	mustWriteFile(t, filepath.Join(hwmon0, "beep_enable"), "1\n", 0o644)

	hwmon1 := filepath.Join(root, "class", "hwmon", "hwmon1")
	device1 := filepath.Join(root, "devices", "platform", "nct6775.656")
	mustMkdirAll(t, hwmon1)
	mustMkdirAll(t, device1)
	mustWriteFile(t, filepath.Join(hwmon1, "name"), "nct6775\n", 0o644)
	mustSymlink(t, device1, filepath.Join(hwmon1, "device"))
	mustWriteFile(t, filepath.Join(device1, "temp1_input"), "30000\n", 0o644)
	mustWriteFile(t, filepath.Join(device1, "temp1_label"), "CPU\n", 0o644)
	mustWriteFile(t, filepath.Join(device1, "fan1_input"), "1200\n", 0o644)
	mustWriteFile(t, filepath.Join(device1, "intrusion0_alarm"), "1\n", 0o644)
	mustWriteFile(t, filepath.Join(device1, "intrusion0_beep"), "0\n", 0o644)
	mustWriteFile(t, filepath.Join(device1, "temp1_type"), "6\n", 0o644)

	cfgText := `
bus i2c-10 "Missing Adapter"
bus i2c-7 "Fixture Adapter"

chip "tmp451-*"
    label temp1 "Old Temp"
    ignore humidity1

chip "tmp451-i2c-7-48"
    label temp1 "CPU Package"
    compute temp1 @+1, @-1
    ignore in0

chip "nct6775-isa-*"
    label temp1 "CPU Tdie"
`
	mustWriteFile(t, filepath.Join(root, "sensors3.conf"), cfgText, 0o644)
	mustMkdirAll(t, filepath.Join(root, "sensors.d"))

	if err := Init(); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer Cleanup()

	var chipNames []string
	for _, chip := range Chips {
		chipNames = append(chipNames, chip.Name())
	}
	wantNames := []string{"nct6775-isa-0290", "tmp451-i2c-7-48"}
	if !slices.Equal(chipNames, wantNames) {
		t.Fatalf("chip names = %v, want %v", chipNames, wantNames)
	}

	tmp, err := GetChip("tmp451-i2c-7-48")
	if err != nil {
		t.Fatalf("GetChip(tmp451) error = %v", err)
	}

	var labels []string
	for _, feat := range tmp.Features {
		labels = append(labels, feat.Label())
	}
	if slices.Contains(labels, "humidity1") || slices.Contains(labels, "in0") {
		t.Fatalf("ignored features leaked into iteration: %v", labels)
	}
	if !slices.Contains(labels, "CPU Package") {
		t.Fatalf("config label not applied: %v", labels)
	}

	var tempFeat Feature
	foundTemp := false
	for _, feat := range tmp.Features {
		if feat.Name() == "temp1" {
			tempFeat = feat
			foundTemp = true
			break
		}
	}
	if !foundTemp {
		t.Fatalf("temp1 feature not found")
	}
	if tempFeat.rec.compute == nil {
		t.Fatalf("temp1 compute rule missing")
	}
	var tempSubs []sf.SubFeature
	for sub := range tempFeat.SubFeatures {
		tempSubs = append(tempSubs, sub)
	}
	if !slices.Equal(tempSubs, []sf.SubFeature{sf.TEMP_INPUT, sf.TEMP_MAX, sf.TEMP_TYPE}) {
		t.Fatalf("temp1 subfeatures = %v", tempSubs)
	}
	if got, err := os.ReadFile(tempFeat.rec.subs[0].path); err != nil {
		t.Fatalf("debug read %q: %v", tempFeat.rec.subs[0].path, err)
	} else if string(got) != "42000\n" {
		t.Fatalf("debug read = %q", string(got))
	}
	if got, err := tempFeat.evalCompute(tempFeat.rec.compute.fromProc, 42, 1); err != nil {
		t.Fatalf("evalCompute error = %v expr=%s", err, dumpExpr(tempFeat.rec.compute.fromProc))
	} else if got != 43 {
		t.Fatalf("evalCompute = %v, want 43", got)
	}

	val, err := tempFeat.GetValue(sf.TEMP_INPUT)
	if err != nil {
		t.Fatalf("GetValue(temp1_input) error = %v", err)
	}
	if val != 43 {
		t.Fatalf("GetValue(temp1_input) = %v, want 43", val)
	}

	tmpChip, err := tmp.Chip()
	if err != nil {
		t.Fatalf("tmp.Chip() error = %v", err)
	}
	if _, ok := tmpChip.Sensors["CPU Package"]; !ok {
		t.Fatalf("sensor labels = %v, want CPU Package present", keys(tmpChip.Sensors))
	}
	if _, ok := tmpChip.Sensors["humidity1"]; ok {
		t.Fatalf("ignored humidity sensor present")
	}

	nct, err := GetChip("nct6775-isa-0290")
	if err != nil {
		t.Fatalf("GetChip(nct6775) error = %v", err)
	}
	if nct.Adapter() != "ISA adapter" {
		t.Fatalf("adapter = %q, want ISA adapter", nct.Adapter())
	}

	var intrusionFeat Feature
	foundIntrusion := false
	var nctFeatureNames []string
	for _, feat := range nct.Features {
		nctFeatureNames = append(nctFeatureNames, feat.Name())
		if feat.Name() == "intrusion0" {
			intrusionFeat = feat
			foundIntrusion = true
			break
		}
	}
	if !foundIntrusion {
		t.Fatalf("intrusion0 feature not found in %v", nctFeatureNames)
	}
	sensor, err := intrusionFeat.Sensor()
	if err != nil {
		t.Fatalf("intrusion Sensor() error = %v", err)
	}
	intr, ok := sensor.(*IntrusionSensor)
	if !ok || !intr.Alarm() || intr.Beep {
		t.Fatalf("intrusion sensor = %#v", sensor)
	}
}

func TestSetValueMapsWriteErrorsToAccessW(t *testing.T) {
	root := t.TempDir()
	restore := withTestRoots(t, root)
	defer restore()

	mustMkdirAll(t, filepath.Join(root, "class", "hwmon", "hwmon0"))
	mustWriteFile(t, filepath.Join(root, "class", "hwmon", "hwmon0", "name"), "acpitz\n", 0o644)
	mustWriteFile(t, filepath.Join(root, "class", "hwmon", "hwmon0", "temp1_input"), "42000\n", 0o444)
	mustWriteFile(t, filepath.Join(root, "sensors3.conf"), "", 0o644)
	mustMkdirAll(t, filepath.Join(root, "sensors.d"))

	if err := Init(); err != nil {
		t.Fatalf("Init() error = %v", err)
	}
	defer Cleanup()

	chip, err := GetChip("acpitz-virtual-0")
	if err != nil {
		t.Fatalf("GetChip(acpitz) error = %v", err)
	}
	var feat Feature
	for _, f := range chip.Features {
		feat = f
		break
	}
	err = feat.SetValue(sf.TEMP_INPUT, 1)
	if !errors.Is(err, ErrSensorAccessW) {
		t.Fatalf("SetValue error = %v, want %v", err, ErrSensorAccessW)
	}
}

func withTestRoots(t *testing.T, root string) func() {
	t.Helper()
	oldSysfsRoot := sysfsRoot
	oldDefaultConfig := defaultConfigFile
	oldAltConfig := altConfigFile
	oldConfigDir := configDir
	oldStatfs := statfsFunc

	sysfsRoot = root
	defaultConfigFile = filepath.Join(root, "sensors3.conf")
	altConfigFile = filepath.Join(root, "sensors.conf")
	configDir = filepath.Join(root, "sensors.d")
	statfsFunc = func(_ string, st *unix.Statfs_t) error {
		st.Type = 0x62656572
		return nil
	}

	return func() {
		sysfsRoot = oldSysfsRoot
		defaultConfigFile = oldDefaultConfig
		altConfigFile = oldAltConfig
		configDir = oldConfigDir
		statfsFunc = oldStatfs
	}
}

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("MkdirAll(%q): %v", path, err)
	}
}

func mustWriteFile(t *testing.T, path, content string, perm os.FileMode) {
	t.Helper()
	mustMkdirAll(t, filepath.Dir(path))
	if err := os.WriteFile(path, []byte(content), perm); err != nil {
		t.Fatalf("WriteFile(%q): %v", path, err)
	}
	if err := os.Chmod(path, perm); err != nil {
		t.Fatalf("Chmod(%q): %v", path, err)
	}
}

func mustSymlink(t *testing.T, target, link string) {
	t.Helper()
	mustMkdirAll(t, filepath.Dir(link))
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("Symlink(%q -> %q): %v", link, target, err)
	}
}

func keys[K comparable, V any](m map[K]V) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func dumpExpr(e expr) string {
	switch x := e.(type) {
	case numExpr:
		return "num"
	case srcExpr:
		return "@"
	case varExpr:
		return "var(" + string(x) + ")"
	case unaryExpr:
		return string(x.op) + "(" + dumpExpr(x.x) + ")"
	case binaryExpr:
		return "(" + dumpExpr(x.left) + string(x.op) + dumpExpr(x.right) + ")"
	default:
		return "unknown"
	}
}
