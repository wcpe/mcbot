package main

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"runtime"
	"runtime/debug"
	"strings"

	"github.com/wcpe/mcbot/ipcclient"
)

// 只有发布构建注入此值。仍需核对主模块版本，不能用它覆盖真实构建信息。
var releaseVersion string

const unknownVersion = "unknown"

type cliVersion struct {
	Version         string     `json:"version"`
	Build           string     `json:"build"`
	ModuleVersion   string     `json:"moduleVersion"`
	MCProtoVersion  string     `json:"mcprotoVersion"`
	MCProtoReplaced bool       `json:"mcprotoReplaced"`
	Revision        string     `json:"revision"`
	Modified        *bool      `json:"modified"`
	GOOS            string     `json:"goos"`
	GOARCH          string     `json:"goarch"`
	IPC             ipcVersion `json:"ipc"`
}

type ipcVersion struct {
	Version          string   `json:"version"`
	Transport        string   `json:"transport"`
	WorkerVersion    string   `json:"workerVersion"`
	WorkerTransports []string `json:"workerTransports"`
	WorkerFeatures   []string `json:"workerFeatures"`
}

// 仅输出明确允许的字段。替换目录、编译参数和工作区路径均不得进入报告。
func describeVersion(info *debug.BuildInfo, release string) cliVersion {
	v := cliVersion{
		Version: "dev", Build: "development", ModuleVersion: unknownVersion,
		MCProtoVersion: unknownVersion, Revision: unknownVersion,
		GOOS: runtime.GOOS, GOARCH: runtime.GOARCH,
		IPC: ipcVersion{
			Version: ipcclient.ProtocolVersionName, Transport: ipcclient.TransportName, WorkerVersion: botWorkerVersion,
			WorkerTransports: []string{"stdio-json", "grpc"}, WorkerFeatures: workerFeatures(),
		},
	}
	if info == nil {
		return v
	}
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			if ok, _ := regexp.MatchString("^[0-9a-f]{40}([0-9a-f]{24})?$", s.Value); ok {
				v.Revision = s.Value
			}
		case "vcs.modified":
			if s.Value == "true" || s.Value == "false" {
				modified := s.Value == "true"
				v.Modified = &modified
			}
		}
	}
	valid := regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?(\+(incompatible|dirty|incompatible\.dirty))?$`)
	replaced := info.Main.Replace != nil
	for _, dep := range info.Deps {
		replaced = replaced || dep.Replace != nil
		if dep.Path != "github.com/wcpe/mcproto" {
			continue
		}
		if dep.Replace != nil {
			v.MCProtoReplaced = true
			dep = dep.Replace
		}
		switch {
		case valid.MatchString(dep.Version):
			v.MCProtoVersion = dep.Version
		case dep.Version == "(devel)" || (v.MCProtoReplaced && dep.Version == ""):
			v.MCProtoVersion = "local"
		}
	}
	if info.Main.Path != "github.com/wcpe/mcbot" || !valid.MatchString(info.Main.Version) {
		return v
	}
	v.ModuleVersion = info.Main.Version
	if replaced || !valid.MatchString(v.MCProtoVersion) || strings.HasSuffix(v.ModuleVersion, "dirty") || (v.Modified != nil && *v.Modified) {
		return v
	}
	// 固定版本的模块构建带有模块校验和，通常没有 Git 工作树信息。
	module := info.Main.Sum != "" && v.Revision == unknownVersion && v.Modified == nil
	clean := v.Modified != nil && !*v.Modified && v.Revision != unknownVersion
	switch {
	case (clean || module) && release == v.ModuleVersion && !strings.ContainsAny(release, "-+"):
		v.Build, v.Version = "release", release
	case module:
		v.Build, v.Version = "module", v.ModuleVersion
	}
	return v
}

func isVersionArg(arg string) bool {
	return arg == "version" || arg == "--version" || arg == "-version"
}

func runVersion(args []string, out, errOut io.Writer) int {
	asJSON := len(args) == 1 && args[0] == "--json"
	if len(args) != 0 && !asJSON {
		fmt.Fprintln(errOut, "CLI_INVALID_ARGUMENT 用法：mcbot version [--json] 或 mcbot --version [--json]")
		return 2
	}
	info, _ := debug.ReadBuildInfo()
	v := describeVersion(info, releaseVersion)
	var err error
	if asJSON {
		err = json.NewEncoder(out).Encode(v)
	} else {
		modified := unknownVersion
		if v.Modified != nil {
			modified = fmt.Sprint(*v.Modified)
		}
		_, err = fmt.Fprintf(out, "mcbot %s (%s, %s/%s)\nmodule %s\nmcproto %s (replaced=%t)\nrevision %s (modified=%s)\nIPC %s %s\nWorker %s (%s) %s\n",
			v.Version, v.Build, v.GOOS, v.GOARCH, v.ModuleVersion, v.MCProtoVersion, v.MCProtoReplaced, v.Revision, modified,
			v.IPC.Transport, v.IPC.Version, v.IPC.WorkerVersion, strings.Join(v.IPC.WorkerTransports, ", "), strings.Join(v.IPC.WorkerFeatures, ", "))
	}
	if err != nil {
		fmt.Fprintln(errOut, "output_error 输出版本信息失败")
		return 1
	}
	return 0
}
