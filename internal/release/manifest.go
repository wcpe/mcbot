package main

import (
	"bytes"
	"crypto/sha256"
	"debug/buildinfo"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	appModule      = "github.com/wcpe/mcbot"
	protocolModule = "github.com/wcpe/mcproto"
	manifestName   = "manifest.json"
	checksumsName  = "checksums.txt"
	schemaVersion  = 1
)

var (
	stableVersion = regexp.MustCompile(`^v(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)
	fullRevision  = regexp.MustCompile(`^[a-f0-9]{40}([a-f0-9]{24})?$`)
	digestPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type platform struct {
	GOOS   string `json:"goos"`
	GOARCH string `json:"goarch"`
	NpmOS  string `json:"npmOS"`
	NpmCPU string `json:"npmCPU"`
	File   string `json:"file"`
}

// 同一张表决定编译目标、旧下载地址和下游包映射。顺序也是清单格式的一部分。
var targets = []platform{
	{"linux", "amd64", "linux", "x64", "mcbot-linux-amd64"},
	{"linux", "arm64", "linux", "arm64", "mcbot-linux-arm64"},
	{"windows", "amd64", "win32", "x64", "mcbot-windows-amd64.exe"},
	{"darwin", "amd64", "darwin", "x64", "mcbot-darwin-amd64"},
	{"darwin", "arm64", "darwin", "arm64", "mcbot-darwin-arm64"},
}

func (p platform) key() string { return p.GOOS + "/" + p.GOARCH }

type dependency struct {
	Path    string `json:"path"`
	Version string `json:"version"`
}

type asset struct {
	platform
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`
	// 各平台实际链接的模块可能不同，不能跨平台复制依赖列表。
	Dependencies []dependency `json:"dependencies"`
}

type manifest struct {
	SchemaVersion  int     `json:"schemaVersion"`
	Version        string  `json:"version"`
	Revision       string  `json:"revision"`
	GoVersion      string  `json:"goVersion"`
	MCProtoVersion string  `json:"mcprotoVersion"`
	Assets         []asset `json:"assets"`
}

func (m manifest) validate() error {
	if m.SchemaVersion != schemaVersion || !stableVersion.MatchString(m.Version) ||
		!fullRevision.MatchString(m.Revision) || !stableVersion.MatchString(m.MCProtoVersion) ||
		!strings.HasPrefix(m.GoVersion, "go1.") {
		return fmt.Errorf("清单格式、版本或提交信息无效")
	}
	if len(m.Assets) != len(targets) {
		return fmt.Errorf("需要 %d 个平台，实际 %d 个", len(targets), len(m.Assets))
	}
	for i, a := range m.Assets {
		if a.platform != targets[i] {
			return fmt.Errorf("第 %d 项平台缺失、重复、未知或顺序错误，期望 %s", i+1, targets[i].key())
		}
		if a.Size <= 0 || !digestPattern.MatchString(a.SHA256) {
			return fmt.Errorf("%s 的长度或摘要无效", a.File)
		}
		var prev, proto string
		for _, d := range a.Dependencies {
			if d.Path <= prev || !strings.HasPrefix(d.Version, "v") || strings.ContainsAny(d.Path+d.Version, "\\: \t\r\n") || strings.HasPrefix(d.Path, "/") {
				return fmt.Errorf("%s 的依赖信息不完整或重复", a.File)
			}
			if d.Path == protocolModule {
				proto = d.Version
			}
			prev = d.Path
		}
		if proto != m.MCProtoVersion {
			return fmt.Errorf("%s 的 mcproto 依赖不一致", a.File)
		}
	}
	return nil
}

func hashBytes(b []byte) string {
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// 校验文件使用 sha256sum 可读的两空格格式，额外覆盖清单本身。
func (m manifest) encode() ([]byte, []byte, error) {
	if err := m.validate(); err != nil {
		return nil, nil, err
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return nil, nil, err
	}
	b = append(b, '\n')
	var sums bytes.Buffer
	for _, a := range m.Assets {
		fmt.Fprintf(&sums, "%s  %s\n", a.SHA256, a.File)
	}
	fmt.Fprintf(&sums, "%s  %s\n", hashBytes(b), manifestName)
	return b, sums.Bytes(), nil
}

func regular(path string) (os.FileInfo, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s 不是普通文件", filepath.Base(path))
	}
	return st, nil
}

func readMeta(dir, name string) ([]byte, error) {
	path := filepath.Join(dir, name)
	st, err := regular(path)
	if err != nil {
		return nil, err
	}
	if st.Size() > 1<<20 {
		return nil, fmt.Errorf("%s 超出大小限制", name)
	}
	return os.ReadFile(path)
}

func loadManifest(dir string) (manifest, error) {
	var m manifest
	raw, err := readMeta(dir, manifestName)
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(raw, &m); err != nil {
		return m, err
	}
	canonical, sums, err := m.encode()
	if err != nil {
		return m, err
	}
	// 固定编码同时拒绝重复的 JSON 键、未知字段以及重复校验行。
	if !bytes.Equal(canonical, raw) {
		return m, fmt.Errorf("%s 不是规范编码", manifestName)
	}
	actual, err := readMeta(dir, checksumsName)
	if err != nil {
		return m, err
	}
	if !bytes.Equal(actual, sums) {
		return m, fmt.Errorf("%s 与清单不符", checksumsName)
	}
	return m, nil
}

func inspect(dir string, p platform, version, revision string) (asset, string, string, error) {
	a := asset{platform: p}
	path := filepath.Join(dir, p.File)
	if _, err := regular(path); err != nil {
		return a, "", "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return a, "", "", err
	}
	defer f.Close()
	info, err := buildinfo.Read(f)
	if err != nil {
		return a, "", "", fmt.Errorf("%s 缺少 Go 构建信息: %w", p.File, err)
	}
	if info.Path != appModule+"/cmd/mcbot" || info.Main.Path != appModule || info.Main.Version != version || info.Main.Replace != nil {
		return a, "", "", fmt.Errorf("%s 的模块或版本不符，嵌入版本 %q，期望 %q", p.File, info.Main.Version, version)
	}
	// 不序列化完整构建参数，避免将本地目录和编译环境带入清单。
	settings := make(map[string]string)
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	if settings["GOOS"] != p.GOOS || settings["GOARCH"] != p.GOARCH || settings["CGO_ENABLED"] != "0" ||
		settings["vcs.revision"] != revision || settings["vcs.modified"] != "false" || settings["-trimpath"] != "true" {
		return a, "", "", fmt.Errorf("%s 的编译目标、修订或构建选项不符", p.File)
	}
	var proto string
	for _, d := range info.Deps {
		if d.Replace != nil {
			return a, "", "", fmt.Errorf("%s 包含模块替换", p.File)
		}
		if d.Path == protocolModule {
			proto = d.Version
		}
		a.Dependencies = append(a.Dependencies, dependency{d.Path, d.Version})
	}
	slices.SortFunc(a.Dependencies, func(a, b dependency) int { return strings.Compare(a.Path, b.Path) })
	h := sha256.New()
	a.Size, err = io.Copy(h, f)
	if err != nil {
		return a, "", "", err
	}
	a.SHA256 = hex.EncodeToString(h.Sum(nil))
	return a, info.GoVersion, proto, nil
}

// 完整校验拒绝额外文件。单平台校验只打开指定文件，但仍核对全部五项的结构和校验文件。
func verify(dir, target, version, revision string) (manifest, error) {
	m, err := loadManifest(dir)
	if err != nil {
		return m, err
	}
	if version != "" && version != m.Version || revision != "" && revision != m.Revision {
		return m, fmt.Errorf("清单版本或修订与指定值不符")
	}
	if target == "" {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return m, err
		}
		if len(entries) != len(targets)+2 {
			return m, fmt.Errorf("目录应仅包含五个平台文件、清单和校验文件")
		}
		// Windows 和部分 macOS 文件系统按名称打开时会忽略大小写。
		names := map[string]bool{manifestName: true, checksumsName: true}
		for _, p := range targets {
			names[p.File] = true
		}
		for _, entry := range entries {
			if !names[entry.Name()] {
				return m, fmt.Errorf("目录包含非约定文件名 %q", entry.Name())
			}
		}
	}
	matched := false
	for _, expected := range m.Assets {
		if target != "" && expected.key() != target {
			continue
		}
		matched = true
		actual, goVersion, proto, err := inspect(dir, expected.platform, m.Version, m.Revision)
		if err != nil {
			return m, err
		}
		if goVersion != m.GoVersion || proto != m.MCProtoVersion || !slices.Equal(actual.Dependencies, expected.Dependencies) ||
			actual.Size != expected.Size || actual.SHA256 != expected.SHA256 {
			return m, fmt.Errorf("%s 的版本、依赖、长度或 SHA-256 校验失败", expected.File)
		}
	}
	if !matched {
		return m, fmt.Errorf("未知平台 %q", target)
	}
	return m, nil
}
