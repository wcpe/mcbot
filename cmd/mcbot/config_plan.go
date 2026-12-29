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
	SchemaVersion int `json:"schemaVersion"`
	Server        struct {
		Address  string          `json:"address"`
		Protocol json.RawMessage `json:"protocol"`
	} `json:"server"`
	Profile struct {
		Loader   string   `json:"loader"`
		Mods     []string `json:"mods"`
		Channels []string `json:"channels"`
	} `json:"profile"`
	Groups []fileGroup `json:"groups"`
	Run    struct {
		TimeoutMS int64 `json:"timeoutMs"`
	} `json:"run"`
	Scenario struct {
		Key   string     `json:"key"`
		Steps []fileStep `json:"steps"`
	} `json:"scenario"`
}

type fileGroup struct {
	Name      string   `json:"name"`
	Usernames []string `json:"usernames"`
}

type fileStep struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	TimeoutMS int64  `json:"timeoutMs"`
	Command   string `json:"command"`
	bot.ActionRequest
}

type filePlan struct {
	Address   string
	Protocol  int32
	Profile   *modproto.SimProfile
	Groups    []fileGroup
	TimeoutMS int64
	Scenario  scenarioPlan
}

func (c fileConfig) plan() (*filePlan, *configError) {
	addr := c.Server.Address
	host, _, _ := net.SplitHostPort(addr)
	if !validServerAddress(addr) || strings.HasPrefix(addr, "[") && net.ParseIP(host) == nil {
		return nil, invalidConfig("$.server.address", "需要主机和有效端口")
	}
	protocolName := strings.Trim(string(c.Server.Protocol), `"`)
	if protocolName == "" {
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
	loader := c.Profile.Loader
	if loader == "vanilla" {
		loader = ""
	}
	profile, err := parseModProfile(loader, strings.Join(c.Profile.Mods, ","), strings.Join(c.Profile.Channels, ","))
	if err != nil {
		return nil, invalidConfig("$.profile", "客户端画像无效")
	}
	if c.Run.TimeoutMS == 0 {
		c.Run.TimeoutMS = 60000
	}
	p := &filePlan{Address: addr, Protocol: protocol, Profile: profile, Groups: c.Groups, TimeoutMS: c.Run.TimeoutMS}
	names, users := map[string]bool{}, map[string]bool{}
	for i, group := range c.Groups {
		if names[group.Name] {
			return nil, invalidConfig(fmt.Sprintf("$.groups[%d].name", i), "分组名称重复")
		}
		names[group.Name] = true
		for j, user := range group.Usernames {
			key := strings.ToLower(user)
			if !validBotUsername(user) || users[key] || len(users) >= 64 {
				return nil, invalidConfig(fmt.Sprintf("$.groups[%d].usernames[%d]", i, j), "名称重复、无效或总人数超过 64")
			}
			users[key] = true
		}
	}
	p.Scenario = scenarioPlan{Key: c.Scenario.Key, Percent: 100, index: make(map[string]int)}
	for i, input := range c.Scenario.Steps {
		at := fmt.Sprintf("$.scenario.steps[%d]", i)
		if _, dup := p.Scenario.index[input.ID]; dup {
			return nil, invalidConfig(at+".id", "步骤标识重复")
		}
		s, problem := input.prepare(actions, at)
		if problem != nil {
			return nil, problem
		}
		p.Scenario.index[s.ID] = i
		p.Scenario.Steps = append(p.Scenario.Steps, s)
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
			return s, invalidConfig(at+".command", "需要以 / 开头的非空命令，不支持模板")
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
