// Package sysstat reads the host readouts the dashboard shows: CPU load, CPU
// temperature, memory use, and free space on the staging filesystem.
//
// The values come from /proc and /sys, which the interface polls every few
// seconds. One poll is a handful of small file reads and one statfs, so the
// cost is noise next to a rip or an encode. Nothing here runs on a timer of its
// own; the polling exists only on the client side.
//
// Only the CPU and memory files are required. A machine without a readable
// temperature sensor reports no temperature instead of failing the readout,
// and a staging directory that does not exist yet reports no free space rather
// than creating it.
package sysstat

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Default locations of the files and directories that Options can override.
const (
	defaultProcStat    = "/proc/stat"
	defaultProcMeminfo = "/proc/meminfo"
	defaultThermalDir  = "/sys/class/thermal"
	defaultHwmonDir    = "/sys/class/hwmon"
)

// Options names the files and directories the reader looks at. An empty field
// takes the Linux default. The fields exist so that a test can point the
// reader at fixtures instead of the live host.
type Options struct {
	// ProcStat is the file with the aggregate CPU counters, normally
	// /proc/stat.
	ProcStat string
	// ProcMeminfo is the file with the memory totals, normally
	// /proc/meminfo.
	ProcMeminfo string
	// ThermalDir holds the thermal zones, normally /sys/class/thermal.
	ThermalDir string
	// HwmonDir holds the hardware monitoring chips, normally
	// /sys/class/hwmon.
	HwmonDir string
}

// Snapshot is one reading of the host. A field that the host cannot report is
// null, which the interface shows as a dash rather than as zero.
type Snapshot struct {
	// CPUPercent is the share of the CPU time that was busy since the
	// previous reading. It is null for the first reading of a process, when
	// there is no interval to compare against.
	CPUPercent *float64 `json:"cpu_percent"`
	// CPUTemperatureC is the CPU temperature in degrees Celsius, from the
	// best sensor the machine offers.
	CPUTemperatureC *float64 `json:"cpu_temperature_c"`
	// MemoryTotalBytes, MemoryAvailableBytes, and MemoryUsedBytes describe
	// the RAM. Used is total minus available, which is what the kernel
	// considers occupied.
	MemoryTotalBytes     int64 `json:"memory_total_bytes"`
	MemoryAvailableBytes int64 `json:"memory_available_bytes"`
	MemoryUsedBytes      int64 `json:"memory_used_bytes"`
	// StagingFreeBytes and StagingTotalBytes describe the filesystem that
	// holds the staging directory. Both are null when the directory does not
	// exist or its filesystem cannot be inspected.
	StagingFreeBytes  *int64 `json:"staging_free_bytes"`
	StagingTotalBytes *int64 `json:"staging_total_bytes"`
}

// Reader produces snapshots. It remembers the previous CPU counters, because
// the kernel reports totals since boot and utilization is the difference
// between two readings.
type Reader struct {
	opts Options

	mu      sync.Mutex
	prev    cpuTimes
	hasPrev bool
}

// New returns a reader for the given locations. It takes one CPU reading right
// away, so the first request can report the interval since start-up instead of
// nothing; a failed reading is not fatal, the first request then primes the
// counters and reports no percentage yet.
func New(opts Options) *Reader {
	r := &Reader{opts: withDefaults(opts)}
	if times, err := readCPUTimes(r.opts.ProcStat); err == nil {
		r.prev = times
		r.hasPrev = true
	}
	return r
}

// Sample reads one snapshot. stagingDir names the staging filesystem whose
// space is reported. The error covers the CPU and memory files only: without
// them there is nothing to show. A missing sensor or staging directory is an
// absent field, not a failure.
func (r *Reader) Sample(stagingDir string) (Snapshot, error) {
	var snapshot Snapshot

	percent, hasLoad, err := r.cpuPercent()
	if err != nil {
		return Snapshot{}, err
	}
	if hasLoad {
		snapshot.CPUPercent = &percent
	}

	memory, err := readMemory(r.opts.ProcMeminfo)
	if err != nil {
		return Snapshot{}, err
	}
	snapshot.MemoryTotalBytes = int64(memory.total)
	snapshot.MemoryAvailableBytes = int64(memory.available)
	snapshot.MemoryUsedBytes = int64(memory.total - memory.available)

	snapshot.CPUTemperatureC = r.cpuTemperature()
	snapshot.StagingFreeBytes, snapshot.StagingTotalBytes = stagingSpace(stagingDir)
	return snapshot, nil
}

func withDefaults(opts Options) Options {
	if opts.ProcStat == "" {
		opts.ProcStat = defaultProcStat
	}
	if opts.ProcMeminfo == "" {
		opts.ProcMeminfo = defaultProcMeminfo
	}
	if opts.ThermalDir == "" {
		opts.ThermalDir = defaultThermalDir
	}
	if opts.HwmonDir == "" {
		opts.HwmonDir = defaultHwmonDir
	}
	return opts
}

// cpuTimes is one reading of the aggregate CPU counters.
type cpuTimes struct {
	// total is all CPU time the kernel accounts for.
	total uint64
	// busy is the part of total that was not idle or waiting for I/O.
	busy uint64
}

// cpuPercent reports the utilization of the interval since the previous
// reading, and whether there was an interval it can use. A counter that went
// backwards, which a file rewrite in a test can cause, is treated as no usable
// interval.
func (r *Reader) cpuPercent() (percent float64, hasLoad bool, err error) {
	current, err := readCPUTimes(r.opts.ProcStat)
	if err != nil {
		return 0, false, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	if r.hasPrev && current.total > r.prev.total && current.busy >= r.prev.busy {
		total := current.total - r.prev.total
		busy := current.busy - r.prev.busy
		if busy <= total {
			percent = float64(busy) / float64(total) * 100
			hasLoad = true
		}
	}

	r.prev = current
	r.hasPrev = true
	return percent, hasLoad, nil
}

// readCPUTimes reads the "cpu" line of /proc/stat, which sums every core.
//
// The kernel reports guest and guest_nice time as part of user and nice, so
// those two counts are left out of the total; adding them would count the same
// time twice and make the load look lower than it is. Idle and iowait are not
// busy time: a disc that is waiting for the drive should not look like a busy
// CPU.
func readCPUTimes(path string) (cpuTimes, error) {
	file, err := os.Open(path)
	if err != nil {
		return cpuTimes{}, err
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) < 5 || fields[0] != "cpu" {
			continue
		}

		counters := make([]uint64, 0, len(fields)-1)
		for _, field := range fields[1:] {
			value, err := strconv.ParseUint(field, 10, 64)
			if err != nil {
				return cpuTimes{}, fmt.Errorf("%s: %w", path, err)
			}
			counters = append(counters, value)
		}
		// The fields are user, nice, system, idle, iowait, irq, softirq,
		// steal, guest, guest_nice.
		if len(counters) > 8 {
			counters = counters[:8]
		}
		if len(counters) < 4 {
			return cpuTimes{}, fmt.Errorf("%s: the cpu line is incomplete", path)
		}

		var total, idle uint64
		for index, value := range counters {
			total += value
			if index == 3 || index == 4 {
				idle += value
			}
		}
		return cpuTimes{total: total, busy: total - idle}, nil
	}
	if err := scanner.Err(); err != nil {
		return cpuTimes{}, err
	}
	return cpuTimes{}, fmt.Errorf("%s has no aggregate cpu line", path)
}

// memory is one reading of /proc/meminfo in bytes.
type memory struct {
	total     uint64
	available uint64
}

// readMemory reads MemTotal and MemAvailable. Available is what a new
// allocation can use without swapping, which is the number the kernel itself
// recommends; MemFree alone would count page cache as occupied. A kernel that
// predates MemAvailable falls back to MemFree, which overstates the use but
// never invents numbers.
func readMemory(path string) (memory, error) {
	file, err := os.Open(path)
	if err != nil {
		return memory{}, err
	}
	defer file.Close()

	var (
		total, available, free uint64
		seenTotal, seenAvail   bool
		seenFree               bool
	)

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		key, value, found := strings.Cut(scanner.Text(), ":")
		if !found {
			continue
		}

		fields := strings.Fields(value)
		if len(fields) == 0 {
			continue
		}
		size, err := strconv.ParseUint(fields[0], 10, 64)
		if err != nil {
			return memory{}, fmt.Errorf("%s: %s: %w", path, key, err)
		}
		// Every value in meminfo is in KiB, except HugePages counts, which
		// this function does not read.
		size *= 1024

		switch key {
		case "MemTotal":
			total, seenTotal = size, true
		case "MemAvailable":
			available, seenAvail = size, true
		case "MemFree":
			free, seenFree = size, true
		}
	}
	if err := scanner.Err(); err != nil {
		return memory{}, err
	}
	if !seenTotal || total == 0 {
		return memory{}, fmt.Errorf("%s has no MemTotal", path)
	}
	if !seenAvail {
		if !seenFree {
			return memory{}, fmt.Errorf("%s has neither MemAvailable nor MemFree", path)
		}
		available = free
	}
	if available > total {
		available = total
	}
	return memory{total: total, available: available}, nil
}

// sensor is one temperature input of a chip or zone.
type sensor struct {
	label   string
	celsius float64
}

// chip is one hardware monitoring chip with its temperature inputs.
type chip struct {
	name    string
	sensors []sensor
}

// packageTemp returns the input whose label names the package, which is the
// value the operator expects from a CPU sensor.
func (c chip) packageTemp() (float64, bool) {
	for _, sensor := range c.sensors {
		if strings.HasPrefix(strings.ToLower(sensor.label), "package") {
			return sensor.celsius, true
		}
	}
	return 0, false
}

// maxTemp returns the hottest input of the chip.
func (c chip) maxTemp() (float64, bool) {
	var (
		best  float64
		found bool
	)
	for _, sensor := range c.sensors {
		if !found || sensor.celsius > best {
			best, found = sensor.celsius, true
		}
	}
	return best, found
}

// zone is one thermal zone.
type zone struct {
	kind    string
	celsius float64
}

// hardwareSensorKinds are the thermal zone types that measure the CPU package
// itself. Board sensors such as the ACPI thermal zone measure something near
// the CPU and are only used when nothing better exists.
var hardwareSensorKinds = map[string]bool{
	"x86_pkg_temp": true,
	"cpu-thermal":  true,
	"cpu_thermal":  true,
	"soc-thermal":  true,
	"soc_thermal":  true,
}

// cpuTemperature returns the CPU temperature in degrees Celsius, or nil when
// the machine offers no sensor this code understands.
//
// The preference order is package sensor, then a CPU thermal zone, then the
// ACPI board sensor. The first two measure the CPU die; the ACPI zone measures
// the board and reads a few degrees cooler, so it is a last resort rather than
// a substitute.
func (r *Reader) cpuTemperature() *float64 {
	chips := readHwmonChips(r.opts.HwmonDir)
	zones := readThermalZones(r.opts.ThermalDir)

	for _, name := range []string{"coretemp", "k10temp", "zenpower"} {
		for _, c := range chips {
			if c.name != name {
				continue
			}
			if value, ok := c.packageTemp(); ok {
				return &value
			}
			if value, ok := c.maxTemp(); ok {
				return &value
			}
		}
	}

	for _, zone := range zones {
		if hardwareSensorKinds[zone.kind] {
			value := zone.celsius
			return &value
		}
	}

	for _, c := range chips {
		if c.name != "acpitz" {
			continue
		}
		if value, ok := c.maxTemp(); ok {
			return &value
		}
	}
	for _, zone := range zones {
		if zone.kind == "acpitz" {
			value := zone.celsius
			return &value
		}
	}
	return nil
}

// readHwmonChips reads the temperature inputs of every chip below dir. A chip
// whose name or inputs cannot be read is skipped: sysfs entries come and go
// with the hardware, and one unreadable chip should not hide the others.
func readHwmonChips(dir string) []chip {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var chips []chip
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(dir, entry.Name())

		name, err := readTrimmed(filepath.Join(path, "name"))
		if err != nil {
			continue
		}

		inputs, err := filepath.Glob(filepath.Join(path, "temp*_input"))
		if err != nil {
			continue
		}

		var sensors []sensor
		for _, input := range inputs {
			celsius, err := readCelsius(input)
			if err != nil {
				continue
			}
			base := strings.TrimSuffix(filepath.Base(input), "_input")
			label, _ := readTrimmed(filepath.Join(path, base+"_label"))
			sensors = append(sensors, sensor{label: label, celsius: celsius})
		}
		if len(sensors) > 0 {
			chips = append(chips, chip{name: name, sensors: sensors})
		}
	}
	return chips
}

// readThermalZones reads the type and temperature of every thermal zone below
// dir.
func readThermalZones(dir string) []zone {
	paths, err := filepath.Glob(filepath.Join(dir, "thermal_zone*"))
	if err != nil {
		return nil
	}

	var zones []zone
	for _, path := range paths {
		kind, err := readTrimmed(filepath.Join(path, "type"))
		if err != nil {
			continue
		}
		celsius, err := readCelsius(filepath.Join(path, "temp"))
		if err != nil {
			continue
		}
		zones = append(zones, zone{kind: kind, celsius: celsius})
	}
	return zones
}

// readCelsius reads a sensor file. sysfs reports millidegrees, and a few reads
// sporadically return zero or an implausible number; those are treated as
// unreadable rather than shown on the dashboard.
func readCelsius(path string) (float64, error) {
	text, err := readTrimmed(path)
	if err != nil {
		return 0, err
	}
	milli, err := strconv.ParseInt(text, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", path, err)
	}

	celsius := float64(milli) / 1000
	if celsius <= 0 || celsius > 200 {
		return 0, fmt.Errorf("%s reports an implausible temperature of %.1f °C", path, celsius)
	}
	return celsius, nil
}

func readTrimmed(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

// stagingSpace reports the free and total space of the filesystem that holds
// path. A missing directory is not an error the caller has to handle: a fresh
// installation has no staging directory before the first scan, and the
// readout simply has nothing to show.
func stagingSpace(path string) (*int64, *int64) {
	if path == "" {
		return nil, nil
	}
	free, total, err := statfs(path)
	if err != nil {
		return nil, nil
	}
	return &free, &total
}

// FreeBytes returns the space available to this user on the filesystem that
// holds path. Unlike the dashboard readout, this is the check the rip worker
// makes before it starts a title, so the caller decides whether the directory
// has to exist first.
func FreeBytes(path string) (int64, error) {
	free, _, err := statfs(path)
	if err != nil {
		return 0, err
	}
	return free, nil
}

func statfs(path string) (free, total int64, err error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, 0, err
	}
	size := int64(stat.Bsize)
	return int64(stat.Bavail) * size, int64(stat.Blocks) * size, nil
}
