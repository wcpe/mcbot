package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
)

// 演示文件也是加载器的配对测试输入，安装单个可执行文件即可离线初始化。
//
//go:embed testdata/scenario.yaml
var exampleYAML []byte

//go:embed testdata/scenario.json
var exampleJSON []byte

const defaultConfigPath = "scenario.yaml"

type configReport struct {
	Command  string `json:"command"`
	OK       bool   `json:"ok"`
	Code     string `json:"code,omitempty"`
	At       string `json:"at,omitempty"`
	Message  string `json:"message"`
	Source   string `json:"source,omitempty"`
	Platform string `json:"platform,omitempty"`
	Version  string `json:"version,omitempty"`
	Warning  string `json:"warning,omitempty"`
	Protocol int32  `json:"protocol,omitempty"`
	Bots     int    `json:"bots,omitempty"`
	Steps    int    `json:"steps,omitempty"`
}

func (p *processControl) runConfigCLI(command string, args []string, out, errOut io.Writer) int {
	asJSON := slices.Contains(args, "--json")
	report := configReport{Command: command}
	status, problem := p.configCommand(&report, args)
	report.OK = status == 0
	if problem != nil {
		report.Code, report.At, report.Message = problem.Code, problem.At, problem.Message
	}
	var err error
	switch {
	case asJSON:
		err = json.NewEncoder(out).Encode(report)
	case problem != nil:
		_, err = fmt.Fprintln(errOut, problem)
	default:
		msg := report.Message
		if report.Platform != "" {
			msg += fmt.Sprintf("  mcbot %s %s %s", report.Version, report.Platform, report.Source)
		}
		if report.Protocol != 0 {
			msg += fmt.Sprintf("  协议 %d，%d 名 Bot，每名 %d 步", report.Protocol, report.Bots, report.Steps)
		}
		if report.Warning != "" {
			msg += "\n" + report.Warning
		}
		_, err = fmt.Fprintln(out, msg)
	}
	if err != nil {
		fmt.Fprintln(errOut, "output_error 输出场景结果失败")
		return 1
	}
	return status
}

func (p *processControl) configCommand(r *configReport, args []string) (int, *configError) {
	var path string
	var help, jsonFlag bool
	for _, a := range args {
		switch {
		case a == "--json" && !jsonFlag:
			jsonFlag = true
		case a == "-h" || a == "--help":
			help = true
		case a != "" && !strings.HasPrefix(a, "-") && path == "":
			path = a
		default:
			return 2, &configError{"CLI_INVALID_ARGUMENT", "$", "仅接受一个文件路径和 --json，请用 --help 查看用法"}
		}
	}
	if help {
		description := map[string]string{
			"init":     "创建本地演示文件，已有文件保持不变",
			"validate": "离线检查全部配置与协议动作",
			"doctor":   "离线诊断平台和配置，无默认文件时检查内嵌示例",
			"run":      "按组和用户名顺序连接服务器并运行场景",
		}
		r.Message = fmt.Sprintf("用法：mcbot %s [文件] [--json]\n%s。默认 scenario.yaml，支持 .yaml、.yml 和 .json。", r.Command, description[r.Command])
		return 0, nil
	}
	implicit := path == ""
	if implicit {
		path = defaultConfigPath
	}
	if r.Command == "init" {
		return initConfig(r, path)
	}
	r.Source = "file"
	if r.Command == "doctor" {
		r.Version = ipcApplicationVersion()
		r.Platform = runtime.GOOS + "/" + runtime.GOARCH
		switch r.Platform {
		case "linux/amd64", "linux/arm64", "windows/amd64", "darwin/amd64", "darwin/arm64":
		default:
			r.Warning = "当前平台无官方预编译制品"
		}
		if implicit {
			if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
				r.Source = "example"
			}
		}
	}
	var plan *filePlan
	var problem *configError
	if r.Source == "example" {
		plan, problem = parseConfig(exampleYAML, ".yaml")
	} else {
		plan, problem = loadConfig(path)
	}
	if problem != nil {
		return 2, problem
	}
	r.Protocol, r.Steps = plan.Protocol, len(plan.Scenario.Steps)
	for _, group := range plan.Groups {
		r.Bots += len(group.Usernames)
	}
	r.Message = "离线配置与协议动作检查通过"
	if r.Command == "run" {
		if problem := plan.execute(p.ctx); problem != nil {
			return 1, problem
		}
		r.Message = "客户端已完成场景"
	}
	return 0, nil
}

func initConfig(r *configReport, path string) (int, *configError) {
	var sample []byte
	switch strings.ToLower(filepath.Ext(path)) {
	case ".yaml", ".yml":
		sample = exampleYAML
	case ".json":
		sample = exampleJSON
	default:
		return 2, invalidConfig("$", "仅支持 .json、.yaml 或 .yml")
	}
	// 独占创建消除先检查再写入的竞态，也拒绝现有符号链接。
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if errors.Is(err, os.ErrExist) {
		return 2, &configError{"CONFIG_EXISTS", "$", "目标已存在，未覆盖"}
	}
	if err != nil {
		return 1, &configError{"CONFIG_WRITE", "$", "无法创建配置文件，请检查父目录和写入权限"}
	}
	_, writeErr := f.Write(sample)
	if closeErr := f.Close(); writeErr != nil || closeErr != nil {
		return 1, &configError{"CONFIG_WRITE", "$", "配置写入未完成，请检查目标文件"}
	}
	r.Message = "已创建本地演示配置"
	return 0, nil
}
