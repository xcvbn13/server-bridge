package agent

import (
	"context"
	"errors"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/xcvbn13/server-bridge/internal/proto"
)

var unitNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9@._:-]{0,255}$`)

func validUnitName(unit string) bool {
	return unitNameRE.MatchString(unit)
}

func listServices(ctx context.Context) (proto.ServiceList, error) {
	unitsOut, _, err := runCmd(ctx, "systemctl", "list-units", "--type=service", "--all", "--no-legend", "--plain", "--no-pager")
	if err != nil {
		return proto.ServiceList{}, err
	}
	filesOut, _, filesErr := runCmd(ctx, "systemctl", "list-unit-files", "--type=service", "--no-legend", "--no-pager")
	if filesErr != nil {
		filesOut = ""
	}
	units := parseServiceUnits(unitsOut, filesOut)
	return proto.ServiceList{Units: units}, nil
}

func parseServiceUnits(unitsOut, filesOut string) []proto.ServiceUnit {
	fileStates := make(map[string]string)
	for _, line := range strings.Split(filesOut, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 {
			fileStates[f[0]] = f[1]
		}
	}
	units := make([]proto.ServiceUnit, 0)
	seen := make(map[string]bool)
	for _, line := range strings.Split(unitsOut, "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "●"))
		if line == "" {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		name := f[0]
		if seen[name] {
			continue
		}
		seen[name] = true
		desc := ""
		if len(f) > 4 {
			desc = strings.Join(f[4:], " ")
		}
		units = append(units, proto.ServiceUnit{
			Name:          name,
			LoadState:     f[1],
			ActiveState:   f[2],
			SubState:      f[3],
			Description:   desc,
			UnitFileState: fileStates[name],
		})
	}
	sort.Slice(units, func(i, j int) bool { return units[i].Name < units[j].Name })
	return units
}

func getService(ctx context.Context, unit string) (proto.ServiceDetail, error) {
	if !validUnitName(unit) {
		return proto.ServiceDetail{}, errors.New("invalid service name")
	}
	props := []string{
		"Id", "Description", "LoadState", "ActiveState", "SubState", "UnitFileState",
		"FragmentPath", "DropInPaths", "MainPID", "ExecMainStartTimestamp",
		"MemoryCurrent", "CPUUsageNSec", "Restart", "RestartUSec",
		"Requires", "Wants", "After", "Before",
	}
	out, _, err := runCmd(ctx, "systemctl", "show", unit, "--no-pager", "--property="+strings.Join(props, ","))
	if err != nil {
		return proto.ServiceDetail{}, err
	}
	return parseServiceDetail(unit, out), nil
}

func parseServiceDetail(unit, out string) proto.ServiceDetail {
	props := make(map[string]string)
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if ok {
			props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	pid, _ := strconv.Atoi(props["MainPID"])
	mem, _ := strconv.ParseUint(props["MemoryCurrent"], 10, 64)
	cpu, _ := strconv.ParseUint(props["CPUUsageNSec"], 10, 64)
	return proto.ServiceDetail{
		Name:                   unit,
		Description:            props["Description"],
		LoadState:              props["LoadState"],
		ActiveState:            props["ActiveState"],
		SubState:               props["SubState"],
		UnitFileState:          props["UnitFileState"],
		FragmentPath:           props["FragmentPath"],
		DropInPaths:            strings.Fields(props["DropInPaths"]),
		MainPID:                pid,
		ExecMainStartTimestamp: props["ExecMainStartTimestamp"],
		MemoryCurrent:          mem,
		CPUUsageNSec:           cpu,
		Restart:                props["Restart"],
		RestartUSec:            props["RestartUSec"],
		Requires:               strings.Fields(props["Requires"]),
		Wants:                  strings.Fields(props["Wants"]),
		After:                  strings.Fields(props["After"]),
		Before:                 strings.Fields(props["Before"]),
	}
}

func serviceLogs(ctx context.Context, unit string, lines int) (proto.ServiceLogs, error) {
	if !validUnitName(unit) {
		return proto.ServiceLogs{}, errors.New("invalid service name")
	}
	if lines <= 0 {
		lines = 200
	}
	if lines > 1000 {
		lines = 1000
	}
	out, _, err := runCmd(ctx, "journalctl", "-u", unit, "-n", strconv.Itoa(lines), "--no-pager", "-o", "json")
	if err != nil {
		return proto.ServiceLogs{}, err
	}
	entries := parseJournalJSON([]byte(out), unit, "app")
	return proto.ServiceLogs{Entries: entries}, nil
}

func serviceAction(ctx context.Context, unit, action string) (proto.ServiceActionResult, error) {
	if !validUnitName(unit) {
		return proto.ServiceActionResult{}, errors.New("invalid service name")
	}
	switch action {
	case "start", "stop", "restart", "enable", "disable", "reset-failed":
	default:
		return proto.ServiceActionResult{}, errors.New("unsupported service action")
	}
	out, _, err := runCmd(ctx, "systemctl", "--no-ask-password", action, unit)
	if err != nil {
		return proto.ServiceActionResult{}, err
	}
	return proto.ServiceActionResult{OK: true, Message: strings.TrimSpace(out)}, nil
}
