package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	publicNPMRegistry = "https://registry.npmjs.org/"
	githubNPMRegistry = "https://npm.pkg.github.com/"
	githubRepository  = "wcpe/mcbot"
	ghcrRepository    = "ghcr.io/wcpe/mcbot"
)

type consumerOptions struct {
	Version     string
	Revision    string
	Channels    string
	Repository  string
	Previous    string
	Report      string
	WorkDir     string
	NPMRegistry string
	GHCRDigest  string
}

type consumerReport struct {
	SchemaVersion int               `json:"schemaVersion"`
	Version       string            `json:"version"`
	Revision      string            `json:"revision"`
	StartedAt     string            `json:"startedAt"`
	FinishedAt    string            `json:"finishedAt"`
	Channels      []consumerChannel `json:"channels"`
}

type consumerChannel struct {
	Name         string   `json:"name"`
	Source       string   `json:"source"`
	Status       string   `json:"status"`
	FailureClass string   `json:"failureClass,omitempty"`
	Version      string   `json:"version,omitempty"`
	Revision     string   `json:"revision,omitempty"`
	Checks       []string `json:"checks,omitempty"`
	Error        string   `json:"error,omitempty"`
}

type consumerRemoteError struct {
	status    int
	retryable bool
}

func (e *consumerRemoteError) Error() string {
	if e.status == 0 {
		return "远端读取失败"
	}
	return fmt.Sprintf("远端返回 HTTP %d", e.status)
}

type consumerCommandError struct {
	retryable bool
	timeout   bool
}

func (e *consumerCommandError) Error() string {
	if e.timeout {
		return "命令超时"
	}
	return "命令退出失败"
}

type githubReleaseRecord struct {
	TagName    string              `json:"tag_name"`
	Draft      bool                `json:"draft"`
	Prerelease bool                `json:"prerelease"`
	Assets     []githubAssetRecord `json:"assets"`
}

type githubAssetRecord struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	Digest             string `json:"digest"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type npmLockfile struct {
	Packages map[string]npmLockPackage `json:"packages"`
}

type npmLockPackage struct {
	Name      string `json:"name"`
	Version   string `json:"version"`
	Resolved  string `json:"resolved"`
	Integrity string `json:"integrity"`
}

func consume(ctx context.Context, options consumerOptions) (resultErr error) {
	if !stableVersion.MatchString(options.Version) || !fullRevision.MatchString(options.Revision) {
		return fmt.Errorf("consume 需要有效的 -version vX.Y.Z 和 -revision 完整提交号")
	}
	if options.Repository == "" || strings.ContainsAny(options.Repository, " \t\r\n") ||
		strings.Count(options.Repository, "/") != 1 {
		return fmt.Errorf("repository 必须是 owner/name")
	}
	channels, err := parseConsumerChannels(options.Channels)
	if err != nil {
		return err
	}
	if options.NPMRegistry == "" {
		options.NPMRegistry = publicNPMRegistry
	}
	registryURL, err := url.Parse(options.NPMRegistry)
	if err != nil || (registryURL.Scheme != "http" && registryURL.Scheme != "https") || registryURL.Host == "" ||
		registryURL.User != nil || registryURL.RawQuery != "" || registryURL.Fragment != "" {
		return fmt.Errorf("npm-registry 必须是没有凭据和查询参数的 HTTP(S) 地址")
	}
	options.NPMRegistry = registryURL.String()
	if !strings.HasSuffix(options.NPMRegistry, "/") {
		options.NPMRegistry += "/"
	}
	workDir := options.WorkDir
	removeWork := false
	if workDir == "" {
		workDir, err = os.MkdirTemp("", "mcbot-consumer-")
		if err != nil {
			return fmt.Errorf("创建独立消费目录失败: %w", err)
		}
		removeWork = true
	} else if err = os.MkdirAll(workDir, 0700); err != nil {
		return fmt.Errorf("创建独立消费目录失败: %w", err)
	} else if entries, readErr := os.ReadDir(workDir); readErr != nil {
		return fmt.Errorf("读取独立消费目录失败: %w", readErr)
	} else if len(entries) != 0 {
		return fmt.Errorf("独立消费目录必须为空")
	}
	if removeWork {
		defer func() {
			if err := os.RemoveAll(workDir); err != nil {
				resultErr = errors.Join(resultErr, errors.New("回收临时消费目录失败，请检查文件占用"))
			}
		}()
	}

	report := consumerReport{
		SchemaVersion: 1,
		Version:       options.Version,
		Revision:      options.Revision,
		StartedAt:     time.Now().UTC().Format(time.RFC3339),
	}
	var failures []string
	for _, channel := range channels {
		result := consumerChannel{Name: channel}
		var channelErr error
		switch channel {
		case "release":
			result.Source = "https://github.com/" + options.Repository + "/releases/tag/" + options.Version
			channelErr = consumeWithBoundedRetry(ctx, channel, func() error { return consumeGitHubRelease(ctx, options, workDir, &result) })
		case "go":
			result.Source = "https://proxy.golang.org/" + appModule + "/@v/" + options.Version + ".mod"
			channelErr = consumeWithBoundedRetry(ctx, channel, func() error { return consumeGoModule(ctx, options, workDir, &result) })
		case "npm":
			result.Source = options.NPMRegistry + "@wcpe/mcbot"
			channelErr = consumeWithBoundedRetry(ctx, channel, func() error { return consumeNPM(ctx, options, workDir, options.NPMRegistry, "npm", &result) })
		case "github":
			result.Source = githubNPMRegistry + "@wcpe/mcbot"
			channelErr = consumeWithBoundedRetry(ctx, channel, func() error { return consumeNPM(ctx, options, workDir, githubNPMRegistry, "github", &result) })
		case "ghcr":
			result.Source = ghcrRepository + "@" + options.GHCRDigest
			channelErr = consumeWithBoundedRetry(ctx, channel, func() error { return consumeGHCR(ctx, options, workDir, &result) })
		}
		if channelErr != nil {
			result.Status = "failed"
			result.FailureClass = consumerFailureClass(channelErr)
			result.Error = publicConsumerError(channelErr)
			failures = append(failures, channel+"（"+result.FailureClass+"）："+result.Error)
		} else {
			result.Status = "passed"
		}
		report.Channels = append(report.Channels, result)
	}
	report.FinishedAt = time.Now().UTC().Format(time.RFC3339)
	if options.Report != "" {
		if err = writeConsumerReport(options.Report, report); err != nil {
			return err
		}
	}
	for _, result := range report.Channels {
		fmt.Printf("%s %s %s %s\n", result.Name, result.Status, result.FailureClass, result.Error)
	}
	if len(failures) != 0 {
		return fmt.Errorf("消费验证失败，%s", strings.Join(failures, "；"))
	}
	return nil
}

func consumeWithBoundedRetry(ctx context.Context, channel string, operation func() error) error {
	for attempt := 0; ; attempt++ {
		err := operation()
		if err == nil || consumerFailureClass(err) != "not-ready" || attempt >= 1 || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(2 * time.Second):
			fmt.Printf("%s not-ready 重查第 %d 次\n", channel, attempt+1)
		}
	}
}

func consumerFailureClass(err error) string {
	var remote *consumerRemoteError
	if errors.As(err, &remote) && remote.retryable {
		return "not-ready"
	}
	var command *consumerCommandError
	if errors.As(err, &command) && command.retryable {
		return "not-ready"
	}
	return "permanent"
}

func parseConsumerChannels(raw string) ([]string, error) {
	allowed := []string{"release", "go", "npm", "github", "ghcr"}
	seen := make(map[string]bool)
	var result []string
	for _, item := range strings.Split(raw, ",") {
		item = strings.TrimSpace(strings.ToLower(item))
		if item == "all" {
			result = append([]string(nil), allowed...)
			break
		}
		if item == "" {
			continue
		}
		if !slices.Contains(allowed, item) {
			return nil, fmt.Errorf("未知消费渠道 %q，可选 release,go,npm,github,ghcr,all", item)
		}
		if !seen[item] {
			seen[item] = true
			result = append(result, item)
		}
	}
	if len(result) == 0 {
		return nil, fmt.Errorf("至少指定一个消费渠道")
	}
	return result, nil
}

func writeConsumerReport(path string, report consumerReport) error {
	data, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return fmt.Errorf("编码消费报告失败: %w", err)
	}
	data = append(data, '\n')
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return fmt.Errorf("创建消费报告目录失败: %w", err)
	}
	if err = os.WriteFile(path, data, 0600); err != nil {
		return fmt.Errorf("写入消费报告失败: %w", err)
	}
	return nil
}

func publicConsumerError(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return "消费命令超时"
	}
	const hidden = "消费命令失败，详细信息未写入公开报告"
	var pathErr *os.PathError
	var linkErr *os.LinkError
	if errors.As(err, &pathErr) || errors.As(err, &linkErr) {
		return hidden
	}
	message := err.Error()
	lower := strings.ToLower(message)
	for _, marker := range []string{":\\", "\\\\", "/tmp/", "/home/", "/users/", "authorization:", "token=", "token:", "bearer "} {
		if strings.Contains(lower, marker) {
			return hidden
		}
	}
	return message
}

func getJSON(ctx context.Context, client *http.Client, url string, value any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("User-Agent", "mcbot-release-consumer")
	if token := os.Getenv("GH_TOKEN"); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return &consumerRemoteError{retryable: true}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &consumerRemoteError{status: response.StatusCode, retryable: response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500}
	}
	if err = json.NewDecoder(io.LimitReader(response.Body, 8<<20)).Decode(value); err != nil {
		return fmt.Errorf("远端 JSON 无效")
	}
	return nil
}

func downloadAsset(ctx context.Context, client *http.Client, asset githubAssetRecord, path string) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, asset.BrowserDownloadURL, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/octet-stream")
	request.Header.Set("User-Agent", "mcbot-release-consumer")
	if token := os.Getenv("GH_TOKEN"); token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, err := client.Do(request)
	if err != nil {
		return &consumerRemoteError{retryable: true}
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &consumerRemoteError{status: response.StatusCode, retryable: response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500}
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer file.Close()
	hash := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(response.Body, 256<<20))
	if err != nil {
		return fmt.Errorf("写入下载文件失败")
	}
	if asset.Size > 0 && size != asset.Size {
		return fmt.Errorf("文件大小不符")
	}
	if asset.Digest != "" && asset.Digest != "sha256:"+hex.EncodeToString(hash.Sum(nil)) {
		return fmt.Errorf("Release 摘要不符")
	}
	return nil
}

func consumeGitHubRelease(ctx context.Context, options consumerOptions, workDir string, result *consumerChannel) error {
	client := &http.Client{Timeout: 2 * time.Minute}
	var release githubReleaseRecord
	url := "https://api.github.com/repos/" + options.Repository + "/releases/tags/" + options.Version
	if err := getJSON(ctx, client, url, &release); err != nil {
		return err
	}
	if release.TagName != options.Version {
		return fmt.Errorf("Release 标签与目标版本不符")
	}
	if release.Draft || release.Prerelease {
		return fmt.Errorf("Release 不是正式公开版本")
	}
	if err := validateConsumerAssets(release.Assets); err != nil {
		return err
	}
	dir := filepath.Join(workDir, "release")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("创建 Release 消费目录失败")
	}
	for _, expected := range release.Assets {
		if err := downloadAsset(ctx, client, expected, filepath.Join(dir, expected.Name)); err != nil {
			return fmt.Errorf("资产 %s：%w", expected.Name, err)
		}
	}
	if _, err := verify(dir, "", options.Version, options.Revision); err != nil {
		return fmt.Errorf("Release 清单校验失败：%w", err)
	}
	if err := smoke(ctx, dir, "", options.Version, options.Revision); err != nil {
		return fmt.Errorf("Release 本机冒烟失败：%w", err)
	}
	result.Version = options.Version
	result.Revision = options.Revision
	result.Checks = []string{"公开 Release", "七项资产", "资产摘要", "清单与依赖", "本机版本", "IPC ready/pong/quit"}
	return nil
}

func validateConsumerAssets(assets []githubAssetRecord) error {
	want := map[string]bool{manifestName: true, checksumsName: true}
	for _, p := range targets {
		want[p.File] = true
	}
	if len(assets) != len(want) {
		return fmt.Errorf("Release 资产数量不符，期望 %d 项，实际 %d 项", len(want), len(assets))
	}
	seen := make(map[string]bool, len(assets))
	for _, asset := range assets {
		if !want[asset.Name] || seen[asset.Name] {
			return fmt.Errorf("Release 缺少约定资产或存在重复资产：%s", asset.Name)
		}
		if asset.Size <= 0 || asset.BrowserDownloadURL == "" {
			return fmt.Errorf("Release 资产 %s 缺少大小或下载地址", asset.Name)
		}
		seen[asset.Name] = true
	}
	for name := range want {
		if !seen[name] {
			return fmt.Errorf("Release 缺少资产 %s", name)
		}
	}
	return nil
}

// 只给本轮隔离缓存开启可写目录，避免普通用户在验收后无法移除只读模块目录。
// 保留测试入口的并行预算，不继承可能改变构建结果的用户 GOFLAGS。
func goConsumerEnv(ctx context.Context, goPath, dir string) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("无法定位独立 Go 消费目录")
	}
	config := filepath.Join(dir, "config")
	env := append(isolatedConsumerEnv(dir),
		"GOWORK=off", "GO111MODULE=on", "GOTOOLCHAIN=local", "GOFLAGS=-modcacherw",
		"APPDATA="+config, "XDG_CONFIG_HOME="+config, "GOENV=off",
		"GOBIN="+filepath.Join(dir, "bin"), "GOMODCACHE="+filepath.Join(dir, "modcache"), "GOCACHE="+filepath.Join(dir, "cache"),
		"GOPROXY=https://proxy.golang.org,direct", "GOSUMDB=sum.golang.org",
	)
	if jobs := os.Getenv("GOMAXPROCS"); jobs != "" {
		env = append(env, "GOMAXPROCS="+jobs)
	}
	// go env 和 go install 都可能在命令退出后继续写入遥测文件。
	// 仅在隔离的配置目录中关闭遥测，避免后台进程与临时目录回收竞争。
	if err := runConsumerCommand(ctx, dir, env, goPath, "telemetry", "off"); err != nil {
		return nil, fmt.Errorf("设置独立 Go 消费的遥测模式失败：%w", err)
	}
	return env, nil
}

func consumeGoModule(ctx context.Context, options consumerOptions, workDir string, result *consumerChannel) error {
	goPath, err := exec.LookPath("go")
	if err != nil {
		return fmt.Errorf("找不到 go 命令")
	}
	dir := filepath.Join(workDir, "go-module")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("创建 Go 模块消费目录失败")
	}
	binDir := filepath.Join(dir, "bin")
	if err := os.MkdirAll(binDir, 0700); err != nil {
		return fmt.Errorf("创建 Go 安装目录失败")
	}
	env, err := goConsumerEnv(ctx, goPath, dir)
	if err != nil {
		return err
	}
	if err := runConsumerCommand(ctx, dir, env, goPath, "install", "-trimpath", appModule+"/cmd/mcbot@"+options.Version); err != nil {
		return fmt.Errorf("go install 失败：%w", err)
	}
	cli := filepath.Join(binDir, "mcbot")
	if runtime.GOOS == "windows" {
		cli += ".exe"
	}
	if err := probeInstalledCLI(ctx, cli, options.Version, options.Revision, "module"); err != nil {
		return err
	}
	if options.Previous != "" {
		if !stableVersion.MatchString(options.Previous) {
			return fmt.Errorf("previous 需要有效的 vX.Y.Z")
		}
		previousDir := filepath.Join(workDir, "go-previous")
		if err := os.MkdirAll(previousDir, 0700); err != nil {
			return fmt.Errorf("创建 Go 回退目录失败")
		}
		previousBin := filepath.Join(previousDir, "bin")
		if err := os.MkdirAll(previousBin, 0700); err != nil {
			return fmt.Errorf("创建 Go 回退安装目录失败")
		}
		previousEnv, err := goConsumerEnv(ctx, goPath, previousDir)
		if err != nil {
			return err
		}
		if err := runConsumerCommand(ctx, previousDir, previousEnv, goPath, "install", "-trimpath", appModule+"/cmd/mcbot@"+options.Previous); err != nil {
			return fmt.Errorf("go 回退版本安装失败：%w", err)
		}
		previousCLI := filepath.Join(previousBin, "mcbot")
		if runtime.GOOS == "windows" {
			previousCLI += ".exe"
		}
		if err := probeInstalledCLI(ctx, previousCLI, options.Previous, "", "module"); err != nil {
			return fmt.Errorf("go 回退版本校验失败：%w", err)
		}
	}
	result.Version = options.Version
	result.Checks = []string{"proxy.golang.org", "GOWORK=off", "冷缓存 go install", "版本", "mcproto 依赖", "IPC ready/pong/quit"}
	if options.Previous != "" {
		result.Checks = append(result.Checks, "固定旧版本回退")
	}
	return nil
}

func consumeNPM(ctx context.Context, options consumerOptions, workDir, registryURL, source string, result *consumerChannel) error {
	npmCommand := "npm"
	if runtime.GOOS == "windows" {
		npmCommand = "npm.cmd"
	}
	npmPath, err := exec.LookPath(npmCommand)
	if err != nil {
		return fmt.Errorf("找不到 npm 命令")
	}
	nodePath, err := exec.LookPath("node")
	if err != nil {
		return fmt.Errorf("找不到 node 命令")
	}
	if source == "github" && os.Getenv("GITHUB_PACKAGES_TOKEN") == "" {
		return fmt.Errorf("GitHub Packages 需要 GITHUB_PACKAGES_TOKEN")
	}
	dir := filepath.Join(workDir, "npm-"+source)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("创建 npm 消费目录失败")
	}
	prefix := filepath.Join(dir, "prefix")
	cache := filepath.Join(dir, "cache")
	userConfig := filepath.Join(dir, "user.npmrc")
	env := isolatedConsumerEnv(dir)
	env = append(env,
		"HOME="+dir, "USERPROFILE="+dir, "npm_config_cache="+cache, "npm_config_prefix="+prefix,
		"npm_config_userconfig="+userConfig, "npm_config_globalconfig="+filepath.Join(dir, "global.npmrc"),
		"npm_config_registry="+registryURL, "npm_config_audit=false", "npm_config_fund=false",
		"npm_config_update_notifier=false", "npm_config_fetch_retries=0", "npm_config_ignore_scripts=true",
	)
	if source == "github" {
		packagesTokenEnv := "GITHUB_" + "PACKAGES_TOKEN"
		config := "@wcpe:registry=" + githubNPMRegistry + "\n//npm.pkg.github.com/:_authToken=${" + packagesTokenEnv + "}\n"
		if err := os.WriteFile(userConfig, []byte(config), 0600); err != nil {
			return fmt.Errorf("写入 npm 注册表配置失败")
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "package.json"), []byte("{\"private\":true}\n"), 0600); err != nil {
		return fmt.Errorf("创建 npm 消费项目失败")
	}
	spec := "@wcpe/mcbot@" + strings.TrimPrefix(options.Version, "v")
	if err := runConsumerCommand(ctx, dir, env, npmPath, "install", "--no-global", "--prefix", dir, "--save-exact", "--include=optional", "--registry", registryURL, spec); err != nil {
		return fmt.Errorf("npm 项目安装失败：%w", err)
	}
	if err := validateNPMLock(dir, registryURL, options.Version); err != nil {
		return fmt.Errorf("npm 锁文件来源校验失败：%w", err)
	}
	local := filepath.Join(dir, "node_modules", "@wcpe", "mcbot", "cli.cjs")
	if err := probeNodeCLI(ctx, nodePath, local, options.Version, options.Revision, "release"); err != nil {
		return err
	}
	if err := runConsumerCommand(ctx, dir, env, npmPath, "ci", "--offline"); err != nil {
		return fmt.Errorf("npm 离线重装失败：%w", err)
	}
	if err := validateNPMLock(dir, registryURL, options.Version); err != nil {
		return fmt.Errorf("npm 离线锁文件来源校验失败：%w", err)
	}
	if err := probeNodeCLI(ctx, nodePath, local, options.Version, options.Revision, "release"); err != nil {
		return fmt.Errorf("npm 离线重装校验失败：%w", err)
	}
	npxDir := filepath.Join(dir, "npx")
	if err := os.MkdirAll(npxDir, 0700); err != nil {
		return fmt.Errorf("创建 npx 目录失败")
	}
	if err := os.WriteFile(filepath.Join(npxDir, "package.json"), []byte("{\"private\":true}\n"), 0600); err != nil {
		return fmt.Errorf("创建 npx 项目失败")
	}
	npxOutput, err := runConsumerCommandOutput(ctx, npxDir, env, npmPath, "exec", "--yes", "--package="+spec, "--", "mcbot", "version", "--json")
	if err != nil {
		return fmt.Errorf("npx 真实注册表安装失败：%w", err)
	}
	if err := checkConsumerVersion(npxOutput, options.Version, options.Revision, "release"); err != nil {
		return fmt.Errorf("npx 版本报告不符：%w", err)
	}
	globalDir := filepath.Join(dir, "global")
	if err := os.MkdirAll(globalDir, 0700); err != nil {
		return fmt.Errorf("创建 npm 全局目录失败")
	}
	globalEnv := append([]string(nil), env...)
	globalEnv = append(globalEnv, "npm_config_prefix="+globalDir)
	if err := runConsumerCommand(ctx, globalDir, globalEnv, npmPath, "install", "--global", "--include=optional", "--registry", registryURL, spec); err != nil {
		return fmt.Errorf("npm 全局安装失败：%w", err)
	}
	globalCLI := filepath.Join(globalDir, "bin", "mcbot")
	if runtime.GOOS == "windows" {
		globalCLI = filepath.Join(globalDir, "mcbot.cmd")
	}
	if err := probeGlobalNPM(ctx, globalCLI, options.Version, options.Revision); err != nil {
		return err
	}
	result.Version = options.Version
	result.Checks = []string{"实际注册表", "项目安装", "离线锁文件重装", "npx", "全局安装", "版本", "平台归档摘要", "IPC ready/pong/quit"}
	return nil
}

func validateNPMLock(dir, registryURL, version string) error {
	raw, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil {
		return fmt.Errorf("无法读取 package-lock.json")
	}
	var lock npmLockfile
	if err := json.Unmarshal(raw, &lock); err != nil {
		return fmt.Errorf("package-lock.json 格式无效")
	}
	release := strings.TrimPrefix(version, "v")
	wrapper, ok := lock.Packages["node_modules/@wcpe/mcbot"]
	if !ok || (wrapper.Name != "" && wrapper.Name != "@wcpe/mcbot") || wrapper.Version != release ||
		!strings.HasPrefix(wrapper.Resolved, registryURL) || wrapper.Integrity == "" {
		return fmt.Errorf("入口包版本、来源或摘要不符")
	}
	target, ok := currentNPMTarget()
	if !ok {
		return fmt.Errorf("当前平台没有发行包映射")
	}
	native, ok := lock.Packages["node_modules/@wcpe/mcbot-"+target]
	if !ok || native.Name != "@wcpe/mcbot" || native.Version != release+"-"+target ||
		!strings.HasPrefix(native.Resolved, registryURL) || native.Integrity == "" {
		return fmt.Errorf("当前平台包版本、来源或摘要不符")
	}
	return nil
}

func currentNPMTarget() (string, bool) {
	for _, target := range targets {
		if target.GOOS == runtime.GOOS && target.GOARCH == runtime.GOARCH {
			return target.NpmOS + "-" + target.NpmCPU, true
		}
	}
	return "", false
}

func consumeGHCR(ctx context.Context, options consumerOptions, workDir string, result *consumerChannel) error {
	if !digestPattern.MatchString(options.GHCRDigest) {
		return fmt.Errorf("GHCR 需要 -ghcr-digest 指定完整的 64 位 sha256 摘要")
	}
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		return fmt.Errorf("当前架构不支持 GHCR 消费验证")
	}
	dockerPath, err := exec.LookPath("docker")
	if err != nil {
		return fmt.Errorf("找不到 docker 命令")
	}
	ref := ghcrRepository + "@sha256:" + options.GHCRDigest
	env := isolatedConsumerEnv(workDir)
	platform := "linux/" + runtime.GOARCH
	if err := runConsumerCommand(ctx, workDir, env, dockerPath, "pull", "--platform", platform, ref); err != nil {
		return fmt.Errorf("GHCR 拉取失败：%w", err)
	}
	out, err := runConsumerCommandOutput(ctx, workDir, env, dockerPath, "run", "--pull=never", "--rm", "-i", "--network", "none", "--read-only", "--platform", platform, ref, "version", "--json")
	if err != nil {
		return fmt.Errorf("GHCR 版本查询失败：%w", err)
	}
	if err := checkConsumerVersion(out, options.Version, options.Revision, "release"); err != nil {
		return fmt.Errorf("GHCR 版本报告不符：%w", err)
	}
	out, err = runConsumerCommandInput(ctx, workDir, env, []byte("{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n"), dockerPath, "run", "--pull=never", "--rm", "-i", "--network", "none", "--read-only", "--platform", platform, ref, "-ipc")
	if err != nil {
		return fmt.Errorf("GHCR IPC 失败：%w", err)
	}
	if err := checkConsumerIPC(out); err != nil {
		return fmt.Errorf("GHCR IPC 结果不符：%w", err)
	}
	result.Version = options.Version
	result.Checks = []string{"固定索引摘要", "实际拉取", "Linux 本机架构", "版本报告", "IPC ready/pong/quit"}
	return nil
}

func isolatedConsumerEnv(dir string) []string {
	keys := []string{
		"PATH", "SystemRoot", "SystemDrive", "ComSpec", "PATHEXT", "ProgramFiles", "ProgramData",
		"CommonProgramFiles", "CommonProgramW6432", "ALLUSERSPROFILE", "PUBLIC", "WINDIR", "OS",
		"PROCESSOR_ARCHITECTURE", "PROCESSOR_IDENTIFIER", "NUMBER_OF_PROCESSORS", "PSModulePath",
		"APPDATA", "LOCALAPPDATA", "GITHUB_PACKAGES_TOKEN", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "NO_PROXY",
	}
	var env []string
	for _, key := range keys {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	for _, key := range []string{"HOME", "USERPROFILE", "TEMP", "TMP", "TMPDIR"} {
		env = append(env, key+"="+dir)
	}
	return env
}

func runConsumerCommand(ctx context.Context, dir string, env []string, name string, args ...string) error {
	_, err := runConsumerCommandInput(ctx, dir, env, nil, name, args...)
	return err
}

func runConsumerCommandOutput(ctx context.Context, dir string, env []string, name string, args ...string) ([]byte, error) {
	return runConsumerCommandInput(ctx, dir, env, nil, name, args...)
}

func runConsumerCommandInput(ctx context.Context, dir string, env []string, input []byte, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(input)
	cmd.WaitDelay = 2 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &consumerCommandError{retryable: true, timeout: true}
		}
		lower := strings.ToLower(stderr.String())
		retryable := strings.Contains(lower, "e404") || strings.Contains(lower, "etarget") ||
			strings.Contains(lower, "429") || strings.Contains(lower, "503") || strings.Contains(lower, "504") ||
			strings.Contains(lower, "connection") || strings.Contains(lower, "network") || strings.Contains(lower, "timed out") ||
			strings.Contains(lower, "temporarily") || strings.Contains(lower, "proxy")
		return nil, &consumerCommandError{retryable: retryable}
	}
	return stdout.Bytes(), nil
}

func probeInstalledCLI(ctx context.Context, path, version, revision, build string) error {
	out, err := runConsumerCommandOutput(ctx, filepath.Dir(path), isolatedConsumerEnv(filepath.Dir(path)), path, "version", "--json")
	if err != nil {
		return fmt.Errorf("Go 安装版本查询失败：%w", err)
	}
	if err := checkConsumerVersion(out, version, revision, build); err != nil {
		return fmt.Errorf("Go 安装版本报告不符：%w", err)
	}
	input := []byte("{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n")
	out, err = runConsumerCommandInput(ctx, filepath.Dir(path), isolatedConsumerEnv(filepath.Dir(path)), input, path, "-ipc")
	if err != nil {
		return fmt.Errorf("Go 安装 IPC 失败：%w", err)
	}
	if err := checkConsumerIPC(out); err != nil {
		return fmt.Errorf("Go 安装 IPC 结果不符：%w", err)
	}
	return nil
}

func probeNodeCLI(ctx context.Context, nodePath, cli, version, revision, build string) error {
	out, err := runConsumerCommandOutput(ctx, filepath.Dir(cli), isolatedConsumerEnv(filepath.Dir(cli)), nodePath, cli, "version", "--json")
	if err != nil {
		return fmt.Errorf("npm 安装版本查询失败：%w", err)
	}
	if err := checkConsumerVersion(out, version, revision, build); err != nil {
		return fmt.Errorf("npm 安装版本报告不符：%w", err)
	}
	input := []byte("{\"cmd\":\"ping\"}\n{\"cmd\":\"quit\"}\n")
	out, err = runConsumerCommandInput(ctx, filepath.Dir(cli), isolatedConsumerEnv(filepath.Dir(cli)), input, nodePath, cli, "-ipc")
	if err != nil {
		return fmt.Errorf("npm 安装 IPC 失败：%w", err)
	}
	if err := checkConsumerIPC(out); err != nil {
		return fmt.Errorf("npm 安装 IPC 结果不符：%w", err)
	}
	return nil
}

func probeGlobalNPM(ctx context.Context, cli, version, revision string) error {
	var command string
	var args []string
	if runtime.GOOS == "windows" {
		command = os.Getenv("ComSpec")
		args = []string{"/d", "/c", cli + " version --json"}
	} else {
		command = cli
		args = []string{"version", "--json"}
	}
	out, err := runConsumerCommandOutput(ctx, filepath.Dir(cli), isolatedConsumerEnv(filepath.Dir(cli)), command, args...)
	if err != nil {
		return fmt.Errorf("npm 全局安装版本查询失败：%w", err)
	}
	if err := checkConsumerVersion(out, version, revision, "release"); err != nil {
		return fmt.Errorf("npm 全局安装版本报告不符：%w", err)
	}
	return nil
}

// 消费检查既验证新程序也验证回退安装。用已发布的版本划分依赖边界，
// 不预定下一个应用版本号，也不能用候选程序替换历史版本的校验基准。
func expectedConsumerProtocol(version string) string {
	if !stableVersion.MatchString(version) {
		return ""
	}
	if rest, ok := strings.CutPrefix(version, "v0."); ok {
		minor, _, _ := strings.Cut(rest, ".")
		n, err := strconv.ParseUint(minor, 10, 64)
		if err != nil {
			return ""
		}
		if n < 34 || version == "v0.34.0" {
			return "v0.13.0"
		}
		if n == 34 || version == "v0.35.0" {
			return "v0.14.0"
		}
		if n == 35 || version == "v0.36.0" || version == "v0.36.1" {
			return "v0.15.0"
		}
		if n == 36 || version == "v0.37.0" {
			return "v0.16.0"
		}
	}
	return "v0.17.0"
}

func checkConsumerVersion(raw []byte, version, revision, build string) error {
	var value struct {
		Version, Build, ModuleVersion, Revision, MCProtoVersion, GOOS, GOARCH string
		Modified, MCProtoReplaced                                             *bool
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("版本 JSON 无效")
	}
	protocol := expectedConsumerProtocol(version)
	if value.Version != version || value.ModuleVersion != version || protocol == "" || value.MCProtoVersion != protocol ||
		value.Build != build || value.GOOS != runtime.GOOS || value.GOARCH != runtime.GOARCH ||
		value.MCProtoReplaced == nil || *value.MCProtoReplaced {
		return fmt.Errorf("版本、修订、平台或 mcproto 依赖不符")
	}
	if build == "module" {
		if value.Revision != "unknown" || value.Modified != nil {
			return fmt.Errorf("模块安装不应携带本地修订信息")
		}
	} else if value.Revision != revision || value.Modified == nil || *value.Modified {
		return fmt.Errorf("发布修订或工作树状态不符")
	}
	return nil
}

func checkConsumerIPC(raw []byte) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	for _, want := range []string{"ready", "pong", "exiting"} {
		var event struct {
			Event string `json:"event"`
		}
		if err := dec.Decode(&event); err != nil || event.Event != want {
			return fmt.Errorf("IPC 缺少 %s 事件", want)
		}
	}
	if dec.Decode(new(json.RawMessage)) != io.EOF {
		return fmt.Errorf("IPC 存在额外输出")
	}
	return nil
}
