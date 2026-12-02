package sysstat

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// writeFile places fixture content at path, creating the parent directory.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("create %s: %v", filepath.Dir(path), err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// statLine renders a /proc/stat with the eight tracked fields and the two
// guest fields, which the reader must not count.
func statLine(user, nice, system, idle, iowait, irq, softirq, steal, guest, guestNice uint64) string {
	return fmt.Sprintf("cpu  %d %d %d %d %d %d %d %d %d %d\ncpu0 1 1 1 1 1 1 1 1 1 1\n",
		user, nice, system, idle, iowait, irq, softirq, steal, guest, guestNice)
}

func TestCPUPercentIsTheDeltaOfTwoReadings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	writeFile(t, path, statLine(100, 0, 100, 800, 0, 0, 0, 0, 0, 0))

	reader := New(Options{ProcStat: path})

	// A second of CPU time passed, of which a tenth was not idle.
	writeFile(t, path, statLine(200, 0, 100, 1700, 0, 0, 0, 0, 0, 0))

	percent, hasLoad, err := reader.cpuPercent()
	if err != nil {
		t.Fatalf("cpuPercent: %v", err)
	}
	if !hasLoad {
		t.Fatal("cpuPercent reported no value for the second reading")
	}
	if math.Abs(percent-10) > 1e-9 {
		t.Errorf("cpuPercent = %v, want 10", percent)
	}
}

func TestCPUPercentIsUnknownWithoutAPreviousReading(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	reader := New(Options{ProcStat: path})

	writeFile(t, path, statLine(100, 0, 100, 800, 0, 0, 0, 0, 0, 0))

	percent, hasLoad, err := reader.cpuPercent()
	if err != nil {
		t.Fatalf("cpuPercent: %v", err)
	}
	if hasLoad {
		t.Errorf("cpuPercent = %v for the first reading, want no value", percent)
	}
}

func TestReadCPUTimesLeavesOutGuestTime(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	// guest and guest_nice are already part of user and nice; counting them
	// again would report 1200 total instead of 1000.
	writeFile(t, path, statLine(100, 0, 100, 800, 0, 0, 0, 0, 100, 100))

	times, err := readCPUTimes(path)
	if err != nil {
		t.Fatalf("readCPUTimes: %v", err)
	}
	if times.total != 1000 {
		t.Errorf("total = %d, want 1000", times.total)
	}
	if times.busy != 200 {
		t.Errorf("busy = %d, want 200", times.busy)
	}
}

func TestReadCPUTimesRejectsAFileWithoutTheAggregateLine(t *testing.T) {
	path := filepath.Join(t.TempDir(), "stat")
	writeFile(t, path, "cpu0 1 1 1 1 1 1 1 1\n")

	if _, err := readCPUTimes(path); err == nil {
		t.Fatal("readCPUTimes accepted a file without a cpu line")
	}
}

func TestReadMemory(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meminfo")
	writeFile(t, path, "MemTotal:       16384000 kB\n"+
		"MemFree:         2000000 kB\n"+
		"MemAvailable:    6000000 kB\n"+
		"Buffers:          100000 kB\n")

	memory, err := readMemory(path)
	if err != nil {
		t.Fatalf("readMemory: %v", err)
	}
	if memory.total != 16384000*1024 {
		t.Errorf("total = %d, want %d", memory.total, 16384000*1024)
	}
	if memory.available != 6000000*1024 {
		t.Errorf("available = %d, want %d", memory.available, 6000000*1024)
	}
}

func TestReadMemoryFallsBackToMemFree(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meminfo")
	writeFile(t, path, "MemTotal:       8000000 kB\nMemFree:        3000000 kB\n")

	memory, err := readMemory(path)
	if err != nil {
		t.Fatalf("readMemory: %v", err)
	}
	if memory.available != 3000000*1024 {
		t.Errorf("available = %d, want MemFree", memory.available)
	}
}

func TestReadMemoryRejectsAnEmptyFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "meminfo")
	writeFile(t, path, "Buffers: 100 kB\n")

	if _, err := readMemory(path); err == nil {
		t.Fatal("readMemory accepted a file without MemTotal")
	}
}

// writeChip creates one hwmon chip with the given inputs. A label of "" leaves
// the chip without a label file, which is how some drivers expose a sensor.
func writeChip(t *testing.T, root, dir, name string, celsius map[string]int64, labels map[string]string) {
	t.Helper()
	path := filepath.Join(root, dir)
	writeFile(t, filepath.Join(path, "name"), name+"\n")
	for sensor, milli := range celsius {
		writeFile(t, filepath.Join(path, sensor+"_input"), fmt.Sprintf("%d\n", milli))
		if label, ok := labels[sensor]; ok {
			writeFile(t, filepath.Join(path, sensor+"_label"), label+"\n")
		}
	}
}

func writeZone(t *testing.T, root, dir, kind string, milli int64) {
	t.Helper()
	path := filepath.Join(root, dir)
	writeFile(t, filepath.Join(path, "type"), kind+"\n")
	writeFile(t, filepath.Join(path, "temp"), fmt.Sprintf("%d\n", milli))
}

func testReader(t *testing.T) (*Reader, string) {
	t.Helper()
	dir := t.TempDir()
	return New(Options{
		HwmonDir:   filepath.Join(dir, "hwmon"),
		ThermalDir: filepath.Join(dir, "thermal"),
	}), dir
}

func TestCPUTemperaturePrefersThePackageSensor(t *testing.T) {
	reader, dir := testReader(t)

	writeChip(t, filepath.Join(dir, "hwmon"), "hwmon0", "acpitz",
		map[string]int64{"temp1": 40000}, nil)
	writeChip(t, filepath.Join(dir, "hwmon"), "hwmon1", "coretemp",
		map[string]int64{"temp1": 55000, "temp2": 61000},
		map[string]string{"temp1": "Package id 0", "temp2": "Core 0"})
	writeZone(t, filepath.Join(dir, "thermal"), "thermal_zone0", "x86_pkg_temp", 45000)

	value := reader.cpuTemperature()
	if value == nil {
		t.Fatal("cpuTemperature reported no value")
	}
	if *value != 55 {
		t.Errorf("temperature = %v, want the package sensor's 55", *value)
	}
}

func TestCPUTemperatureUsesTheHottestCoreWithoutAPackageLabel(t *testing.T) {
	reader, dir := testReader(t)

	writeChip(t, filepath.Join(dir, "hwmon"), "hwmon0", "coretemp",
		map[string]int64{"temp1": 55000, "temp2": 61000},
		map[string]string{"temp1": "Core 0", "temp2": "Core 1"})

	value := reader.cpuTemperature()
	if value == nil {
		t.Fatal("cpuTemperature reported no value")
	}
	if *value != 61 {
		t.Errorf("temperature = %v, want 61", *value)
	}
}

func TestCPUTemperatureFallsBackToTheCPUThermalZone(t *testing.T) {
	reader, dir := testReader(t)

	writeZone(t, filepath.Join(dir, "thermal"), "thermal_zone0", "acpitz", 50000)
	writeZone(t, filepath.Join(dir, "thermal"), "thermal_zone1", "x86_pkg_temp", 45000)

	value := reader.cpuTemperature()
	if value == nil {
		t.Fatal("cpuTemperature reported no value")
	}
	if *value != 45 {
		t.Errorf("temperature = %v, want the CPU zone's 45", *value)
	}
}

func TestCPUTemperatureFallsBackToTheBoardSensor(t *testing.T) {
	reader, dir := testReader(t)

	writeChip(t, filepath.Join(dir, "hwmon"), "hwmon0", "acpitz",
		map[string]int64{"temp1": 40000, "temp2": 42000}, nil)

	value := reader.cpuTemperature()
	if value == nil {
		t.Fatal("cpuTemperature reported no value")
	}
	if *value != 42 {
		t.Errorf("temperature = %v, want the hottest board sensor's 42", *value)
	}
}

func TestCPUTemperatureIsUnknownWithoutASensor(t *testing.T) {
	reader, _ := testReader(t)

	if value := reader.cpuTemperature(); value != nil {
		t.Errorf("cpuTemperature = %v without sensors, want no value", *value)
	}
}

func TestCPUTemperatureIgnoresImplausibleReadings(t *testing.T) {
	reader, dir := testReader(t)

	writeChip(t, filepath.Join(dir, "hwmon"), "hwmon0", "coretemp",
		map[string]int64{"temp1": 0}, map[string]string{"temp1": "Package id 0"})

	if value := reader.cpuTemperature(); value != nil {
		t.Errorf("cpuTemperature = %v for a zero reading, want no value", *value)
	}
}

func TestStagingSpace(t *testing.T) {
	dir := t.TempDir()

	free, total := stagingSpace(dir)
	if free == nil || total == nil {
		t.Fatal("stagingSpace reported no value for an existing directory")
	}
	if *free <= 0 || *total < *free {
		t.Errorf("stagingSpace = %d free of %d, want a positive free value within the total", *free, *total)
	}
}

func TestStagingSpaceIsUnknownForAMissingDirectory(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "staging")

	free, total := stagingSpace(missing)
	if free != nil || total != nil {
		t.Errorf("stagingSpace = (%v, %v) for a missing directory, want no values", free, total)
	}
}

func TestFreeBytes(t *testing.T) {
	dir := t.TempDir()

	free, err := FreeBytes(dir)
	if err != nil {
		t.Fatalf("FreeBytes: %v", err)
	}
	if free <= 0 {
		t.Errorf("FreeBytes = %d, want a positive value", free)
	}

	if _, err := FreeBytes(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("FreeBytes accepted a missing directory")
	}
}

func TestSampleReportsAbsentValuesInsteadOfFailing(t *testing.T) {
	dir := t.TempDir()
	statPath := filepath.Join(dir, "stat")
	meminfoPath := filepath.Join(dir, "meminfo")
	writeFile(t, statPath, "cpu  100 0 100 800 0 0 0 0 0 0\n")
	writeFile(t, meminfoPath, "MemTotal: 1000 kB\nMemAvailable: 400 kB\n")

	reader := New(Options{
		ProcStat:    statPath,
		ProcMeminfo: meminfoPath,
		ThermalDir:  filepath.Join(dir, "thermal"),
		HwmonDir:    filepath.Join(dir, "hwmon"),
	})

	snapshot, err := reader.Sample(filepath.Join(dir, "missing-staging"))
	if err != nil {
		t.Fatalf("Sample: %v", err)
	}
	if snapshot.CPUTemperatureC != nil {
		t.Errorf("temperature = %v, want no value", *snapshot.CPUTemperatureC)
	}
	if snapshot.StagingFreeBytes != nil || snapshot.StagingTotalBytes != nil {
		t.Errorf("staging space = (%v, %v), want no values", snapshot.StagingFreeBytes, snapshot.StagingTotalBytes)
	}
	if snapshot.MemoryUsedBytes != 600*1024 {
		t.Errorf("used memory = %d, want 600 KiB", snapshot.MemoryUsedBytes)
	}
}

func TestSampleFailsWithoutTheCPUFile(t *testing.T) {
	dir := t.TempDir()
	meminfoPath := filepath.Join(dir, "meminfo")
	writeFile(t, meminfoPath, "MemTotal: 1000 kB\nMemAvailable: 400 kB\n")

	reader := New(Options{
		ProcStat:    filepath.Join(dir, "missing-stat"),
		ProcMeminfo: meminfoPath,
	})

	if _, err := reader.Sample(""); err == nil {
		t.Fatal("Sample accepted a missing /proc/stat file")
	}
}
