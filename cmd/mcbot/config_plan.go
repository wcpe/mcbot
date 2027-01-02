package main

import (
	"encoding/json"
	"fmt"
	"net"
	"strings"

	"github.com/wcpe/mcbot/bot"
	"github.com/wcpe/mcproto/modproto"
	"github.com/wcpe/mcproto/version"
)

// 文件入口没有 Worker 的会话字段，也不接受原始协议包或任意 bot_op 参数。
type fileConfig struct {
	Library  bool         `json:"library"`
	Include  []string     `json:"include"`
	Vars     variableDefs `json:"vars"`
	Profiles []struct {
		Name  string      `json:"name"`
		Value fileProfile `json:"value"`
	} `json:"profiles"`
	Fragments []struct {
		Name  string            `json:"name"`
		Steps []json.RawMessage `json:"steps"`
	} `json:"fragments"`
	Server struct {
		Address  string          `json:"address"`
		Protocol json.RawMessage `json:"protocol"`
	} `json:"server"`
	Profile json.RawMessage `json:"profile"`
	Groups  []fileGroup     `json:"groups"`
	Run     struct {
		TimeoutMS        int64 `json:"timeoutMs"`
		MaxConcurrent    int   `json:"maxConcurrent"`
		CleanupTimeoutMS int64 `json:"cleanupTimeoutMs"`
	} `json:"run"`
	Scenario struct {
		Key       string            `json:"key"`
		Steps     []json.RawMessage `json:"steps"`
		OnFailure []json.RawMessage `json:"onFailure"`
		Cleanup   []json.RawMessage `json:"cleanup"`
	} `json:"scenario"`
}

type fileProfile struct {
	Loader   string   `json:"loader"`
	Mods     []string `json:"mods"`
	Channels []string `json:"channels"`
}

type fileStep struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	TimeoutMS int64  `json:"timeoutMs"`
	Command   string `json:"command"`
	bot.ActionRequest
}

type filePlan struct {
	Address       string
	Protocol      int32
	Groups        []groupPlan
	TimeoutMS     int64
	MaxConcurrent int
	Schedule      []launchSlot
}

type groupPlan struct {
	together           int
	Name               string
	Usernames          []string
	Profile            *modproto.SimProfile
	Scenario           scenarioPlan
	Sources            map[string]string
	controls           map[string]*controlPlan
	barriers           map[string]int
	responses          map[string]*responsePlan
	bindings           map[string]*boundStep
	reconnectAttempts  int
	reconnectDelayMS   int64
	onFailure, cleanup *scenarioPlan
	cleanupTimeoutMS   int64
}

func (v fileProfile) build(at string) (*modproto.SimProfile, *configError) {
	if v.Loader == "vanilla" {
		v.Loader = ""
	}
	profile, err := parseModProfile(v.Loader, strings.Join(v.Mods, ","), strings.Join(v.Channels, ","))
	if err != nil {
		return nil, invalidConfig(at, "客户端画像无效")
	}
	return profile, nil
}

func (lib *configLibrary) profile(raw json.RawMessage, at string) (fileProfile, *configError) {
	var value fileProfile
	if len(raw) == 0 {
		return value, nil
	}
	if raw[0] == '"' {
		var name string
		if json.Unmarshal(raw, &name) == nil {
			if v, ok := lib.profiles[name]; ok {
				return v, nil
			}
		}
		return value, invalidConfig(at, "找不到指定画像")
	}
	if json.Unmarshal(raw, &value) != nil {
		return value, invalidConfig(at, "画像格式无效")
	}
	return value, nil
}

func (lib *configLibrary) plan(c *fileConfig, options fileOptions) (*filePlan, *configError) {
	if c.Library {
		return nil, invalidConfig("$.library", "公共文件不能作为入口运行")
	}
	if problem := lib.validateFragments(); problem != nil {
		return nil, problem
	}
	vars, problem := lib.vars.resolve(options)
	if problem != nil {
		return nil, problem
	}
	addr, problem := vars.expand(c.Server.Address, "$.server.address")
	if problem != nil {
		return nil, problem
	}
	if addr != c.Server.Address {
		schema, err := addressSchema()
		if err != nil || schema.Validate(addr) != nil {
			return nil, invalidConfig("$.server.address", "变量展开后的地址无效")
		}
	}
	host, _, _ := net.SplitHostPort(addr)
	if len(addr) > 260 || !validServerAddress(addr) || strings.HasPrefix(addr, "[") && net.ParseIP(host) == nil {
		return nil, invalidConfig("$.server.address", "需要主机和有效端口")
	}
	protocolName, problem := vars.expand(strings.Trim(string(c.Server.Protocol), `"`), "$.server.protocol")
	if problem != nil {
		return nil, problem
	}
	if len(c.Server.Protocol) == 0 {
		protocolName = "763"
	}
	protocol, ok := version.Resolve(protocolName)
	if !ok {
		return nil, invalidConfig("$.server.protocol", "不支持的游戏版本或协议号")
	}
	actions, err := newIPCSession().protocolActions(protocol)
	if err != nil {
		return nil, invalidConfig("$.server.protocol", "无法加载游戏协议")
	}
	defaultProfile, problem := lib.profile(c.Profile, "$.profile")
	if problem != nil {
		return nil, problem
	}
	if options.profile != "" {
		if _, ok := lib.profiles[options.profile]; !ok {
			return nil, invalidConfig("--profile", "找不到指定画像")
		}
	}
	p := &filePlan{Address: addr, Protocol: protocol, TimeoutMS: c.Run.TimeoutMS, MaxConcurrent: max(1, c.Run.MaxConcurrent)}
	if p.TimeoutMS == 0 {
		p.TimeoutMS = 60000
	}
	names, users := map[string]bool{}, map[string]bool{}
	for i, group := range c.Groups {
		at := fmt.Sprintf("$.groups[%d]", i)
		if names[group.Name] {
			return nil, invalidConfig(at+".name", "分组名称重复")
		}
		names[group.Name] = true
		members, problem := group.members(at)
		if problem != nil {
			return nil, problem
		}
		for j, user := range members {
			key := strings.ToLower(user)
			if !validBotUsername(user) || users[key] || len(users) >= 64 {
				field := fmt.Sprintf("%s.usernames[%d]", at, j)
				if group.Count > 0 {
					field = at + ".usernameTemplate"
				}
				return nil, invalidConfig(field, "名称重复、无效或总人数超过 64")
			}
			users[key] = true
		}
		if problem := p.addLaunches(i, group, len(members)); problem != nil {
			return nil, problem
		}
		profile := defaultProfile
		if len(group.Profile) > 0 {
			profile, problem = lib.profile(group.Profile, at+".profile")
			if problem != nil {
				return nil, problem
			}
		}
		if options.profile != "" {
			profile = lib.profiles[options.profile]
		}
		sim, problem := profile.build(at + ".profile")
		if problem != nil {
			return nil, problem
		}
		env := lib.vars.clone()
		if problem = env.overlay(group.Vars, at+".vars"); problem != nil {
			return nil, problem
		}
		scope, problem := env.resolve(options)
		if problem != nil {
			return nil, problem
		}
		if sim != nil && !bot.SupportsModProfile(protocol, sim.Loader) {
			return nil, invalidConfig(at+".profile", "当前协议不支持指定的加载器画像")
		}
		g := groupPlan{Name: group.Name, Usernames: members, Profile: sim,
			reconnectAttempts: group.ReconnectAttempts, reconnectDelayMS: group.ReconnectDelayMS,
			Scenario: scenarioPlan{Key: c.Scenario.Key, Percent: 100, index: make(map[string]int)}, Sources: make(map[string]string)}
		if group.Seed != nil {
			g.Scenario.Seed = *group.Seed
		}
		builder := stepBuilder{lib: lib, vars: scope, actions: actions, group: &g, maxConcurrent: p.MaxConcurrent}
		g.cleanupTimeoutMS = c.Run.CleanupTimeoutMS
		if g.cleanupTimeoutMS == 0 {
			g.cleanupTimeoutMS = 1000
		}
		if g.onFailure, problem = builder.finalSteps("onFailure", c.Scenario.OnFailure); problem != nil {
			return nil, problem
		}
		if g.cleanup, problem = builder.finalSteps("cleanup", c.Scenario.Cleanup); problem != nil {
			return nil, problem
		}
		if problem := builder.compile(c.Scenario.Steps); problem != nil {
			if len(c.Groups) > 1 {
				problem.At = at + " -> " + problem.At
			}
			return nil, problem
		}
		p.Groups = append(p.Groups, g)
	}
	if problem := p.prepareLaunches(); problem != nil {
		return nil, problem
	}
	return p, nil
}

// 文件中的动作在预检时转成已有场景步骤，保持执行、超时和错误分类的单一实现。
func (f fileStep) prepare(actions ipcActionSet, at string) (scenarioStep, *configError) {
	s := scenarioStep{ID: f.ID, Type: f.Type, TimeoutMS: f.TimeoutMS}
	required := f.Type
	switch f.Type {
	case "wait_spawn":
		required = ""
	case "wait":
		required = ""
		s.DurationMS = f.DurationMS
		if s.TimeoutMS != 0 && s.DurationMS > s.TimeoutMS {
			return s, invalidConfig(at+".durationMs", "等待时长超过步骤超时")
		}
	case "send_command":
		required = "command"
		s.Command = f.Command
		if !strings.HasPrefix(f.Command, "/") || strings.TrimSpace(strings.TrimPrefix(f.Command, "/")) == "" || strings.Contains(f.Command, "{{") || strings.Contains(f.Command, "}}") {
			return s, invalidConfig(at+".command", "需要以 / 开头的非空命令，不能有未解析的变量")
		}
	default:
		s.Type, s.Op = "bot_op", f.Type
		if f.Type == bot.ActionSwitchItem {
			s.Op = "held_item"
		}
		if f.Type == bot.ActionMoveTo && f.Radius == 0 {
			f.Radius = .6
		}
		if f.Type != "swing" {
			req := f.ActionRequest
			req.Kind = f.Type
			if err := req.Validate(); err != nil {
				return s, invalidConfig(at, "动作参数无效")
			}
		}
		// 操作名已写入 Op。屏蔽 ActionRequest 的必填 action 字段，避免混入严格解码的参数。
		args, err := json.Marshal(struct {
			bot.ActionRequest
			Kind string `json:"action,omitempty"`
		}{ActionRequest: f.ActionRequest})
		if err != nil {
			return s, invalidConfig(at, "无法编码动作参数")
		}
		s.Args = args
	}
	if required != "" {
		if err := actions.check(required, bot.ActionReadiness{}, "offline"); err != nil {
			return s, &configError{"ACTION_UNSUPPORTED", at + ".type", "当前游戏协议不支持此动作"}
		}
	}
	if err := s.prepare(); err != nil {
		return s, invalidConfig(at, "步骤参数无效")
	}
	return s, nil
}
