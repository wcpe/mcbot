package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// 模拟服务独立声明线上字段，避免生产端改错字段名时测试也随之改变。
type fixtureRelease struct {
	ID            int64  `json:"id"`
	Tag           string `json:"tag_name"`
	Target        string `json:"target_commitish"`
	Name          string `json:"name"`
	Body          string `json:"body"`
	Draft         *bool  `json:"draft,omitempty"`
	Prerelease    *bool  `json:"prerelease,omitempty"`
	Immutable     *bool  `json:"immutable,omitempty"`
	GenerateNotes bool   `json:"generate_release_notes"`
}

type fixtureAsset struct {
	Name   string `json:"name"`
	Size   int    `json:"size"`
	State  string `json:"state"`
	Digest string `json:"digest,omitempty"`
}

type fakeGitHub struct {
	t                  *testing.T
	head, tag, version string
	release            *fixtureRelease
	assets             []fixtureAsset
	failAt             string
	writes             []string
	createTag          func(string, string)
}

// RoundTrip 在内存中接收真实客户端生成的请求，禁止网络回退和覆盖操作。
func (s *fakeGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	t := s.t
	t.Helper()
	w := httptest.NewRecorder()
	if req.Header.Get("Authorization") == "" || req.Header.Get("X-GitHub-Api-Version") == "" {
		t.Fatal("缺少工作流身份或 API 版本")
	}
	path := strings.TrimPrefix(req.URL.Path, "/repos/wcpe/mcbot")
	key := req.Method + " " + path
	upload := key == "POST /releases/42/assets"
	if (upload && req.URL.Host != "uploads.github.com") || (!upload && req.URL.Host != "api.github.com") {
		t.Fatalf("意外的请求地址 %s", req.URL)
	}
	write := func(v any) {
		if err := json.NewEncoder(w).Encode(v); err != nil {
			t.Fatal(err)
		}
	}
	read := func(v any) {
		dec := json.NewDecoder(req.Body)
		dec.DisallowUnknownFields()
		if err := dec.Decode(v); err != nil {
			t.Fatal(err)
		}
	}
	if req.Method != "GET" {
		if key == s.failAt {
			w.WriteHeader(http.StatusServiceUnavailable)
			return w.Result(), nil
		}
		if req.Method == "POST" {
			w.WriteHeader(http.StatusCreated)
		}
	}
	switch key {
	case "GET /git/ref/heads/main", "GET /git/ref/tags/" + s.version:
		sha := s.head
		if strings.HasPrefix(path, "/git/ref/tags/") {
			sha = s.tag
		}
		if sha == "" {
			w.WriteHeader(http.StatusNotFound)
		} else {
			var ref struct {
				Ref    string `json:"ref"`
				Object struct {
					Type string `json:"type"`
					SHA  string `json:"sha"`
				} `json:"object"`
			}
			ref.Ref = "refs/" + strings.TrimPrefix(path, "/git/ref/")
			ref.Object.Type, ref.Object.SHA = "commit", sha
			write(ref)
		}
	case "GET /releases":
		if s.release == nil {
			write([]fixtureRelease{})
		} else {
			write([]*fixtureRelease{s.release})
		}
	case "GET /releases/42/assets":
		write(s.assets)
	case "POST /git/refs":
		var v struct {
			Ref string `json:"ref"`
			SHA string `json:"sha"`
		}
		read(&v)
		if s.tag != "" || v.Ref != "refs/tags/"+s.version || v.SHA != s.head {
			t.Fatal("企图覆盖标签或创建错误目标")
		}
		s.tag = v.SHA
		if s.createTag != nil {
			s.createTag(s.version, s.tag)
		}
		s.writes = append(s.writes, "tag")
	case "POST /releases":
		var v fixtureRelease
		read(&v)
		if s.release != nil || s.tag == "" || v.Target != s.tag || v.Tag != s.version || v.Draft == nil || !*v.Draft || !v.GenerateNotes {
			t.Fatal("未按预期创建草稿")
		}
		v.ID = 42
		v.Immutable, v.Prerelease = new(bool), new(bool)
		s.release = &v
		s.writes = append(s.writes, "draft")
		write(s.release)
	case "POST /releases/42/assets":
		name := req.URL.Query().Get("name")
		if s.release == nil || name == "" || req.Header.Get("Content-Type") != "application/octet-stream" {
			t.Fatal("上传目标或类型错误")
		}
		for _, item := range s.assets {
			if item.Name == name {
				t.Fatalf("覆盖了已有文件 %s", name)
			}
		}
		data, err := io.ReadAll(req.Body)
		if err != nil || int64(len(data)) != req.ContentLength {
			t.Fatal("上传内容不完整")
		}
		a := fixtureAsset{Name: name, Size: len(data), State: "uploaded", Digest: "sha256:" + hashBytes(data)}
		s.assets = append(s.assets, a)
		s.writes = append(s.writes, name)
		write(a)
	case "PATCH /releases/42":
		var v struct {
			Draft      *bool  `json:"draft"`
			MakeLatest string `json:"make_latest"`
		}
		read(&v)
		if !*s.release.Draft || v.Draft == nil || *v.Draft || len(s.assets) != 7 || (s.head != s.tag && v.MakeLatest != "false") {
			t.Fatal("缺少文件、重复公开或旧版本抢占最新版本")
		}
		*s.release.Draft = false
		s.writes = append(s.writes, "publish")
	default:
		t.Fatalf("不允许的 API 操作 %s", key)
	}
	return w.Result(), nil
}

func fixtureGitHub(t *testing.T, revision string) (*fakeGitHub, *github) {
	t.Helper()
	dir := t.TempDir()
	m := exampleManifest()
	if revision != "" {
		m.Revision = revision
	}
	save := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i, a := range m.Assets {
		raw := []byte(a.File)
		m.Assets[i].Size = int64(len(raw))
		m.Assets[i].SHA256 = hashBytes(raw)
		save(a.File, raw)
	}
	raw, sums, err := m.encode()
	if err != nil {
		t.Fatal(err)
	}
	save(manifestName, raw)
	save(checksumsName, sums)
	files, err := releaseFiles(m)
	if err != nil {
		t.Fatal(err)
	}
	s := &fakeGitHub{t: t, head: m.Revision, version: m.Version, assets: []fixtureAsset{}}
	g := newGitHub("fixture", dir, m.Revision, releasePlan{Version: m.Version, Revision: m.Revision}, files)
	g.client.Transport = s
	return s, g
}

func (s *fakeGitHub) expect(want ...string) {
	s.t.Helper()
	if !slices.Equal(s.writes, want) {
		s.t.Fatalf("实际写入 %v，期望 %v", s.writes, want)
	}
	s.writes = nil
}

func TestInterruptedReleaseAndRetry(t *testing.T) {
	dir, run := fixtureRepo(t)
	run("commit", "--allow-empty", "-qm", "feat: 初版")
	run("tag", "v1.2.2")
	run("commit", "--allow-empty", "-qm", "fix: 修复")
	head := run("rev-parse", "HEAD")
	s, g := fixtureGitHub(t, head)
	s.createTag = func(version, sha string) { run("tag", version, sha) }
	execute := func(mode string) error {
		p, err := plan(t.Context(), dir, mode, "", head)
		if err != nil {
			return err
		}
		if p.Existing != (s.tag != "") || p.Version != "v1.2.3" || p.Revision != head {
			t.Fatalf("规划结果错误 %+v", p)
		}
		client := newGitHub("fixture", g.dir, head, p, g.files)
		client.client.Transport = s
		return reconcile(t.Context(), head, mode == "preview", client.channel())
	}
	if err := execute("preview"); err != nil {
		t.Fatal(err)
	}
	s.expect()
	s.failAt = "POST /releases"
	if err := execute("publish"); err == nil {
		t.Fatal("标签创建后中断未报告失败")
	}
	s.expect("tag")
	if run("rev-parse", "refs/tags/v1.2.3") != head {
		t.Fatal("临时仓库目标错误")
	}
	s.failAt = "POST /releases/42/assets"
	if err := execute("publish"); err == nil {
		t.Fatal("上传中断未报告失败")
	}
	s.expect("draft")
	s.failAt = "PATCH /releases/42"
	if err := execute("publish"); err == nil {
		t.Fatal("公开中断未报告失败")
	}
	s.expect("manifest.json", "checksums.txt", "mcbot-linux-amd64", "mcbot-linux-arm64", "mcbot-windows-amd64.exe", "mcbot-darwin-amd64", "mcbot-darwin-arm64")
	s.failAt = ""
	if err := execute("publish"); err != nil {
		t.Fatal(err)
	}
	s.expect("publish")
	if err := execute("publish"); err != nil {
		t.Fatal(err)
	}
	s.expect()
	s.assets = slices.Delete(s.assets, 3, 4)
	if err := execute("publish"); err != nil {
		t.Fatal(err)
	}
	s.expect("mcbot-linux-arm64")
	if run("remote") != "" || run("tag", "--list") != "v1.2.2\nv1.2.3" {
		t.Fatal("意外的远端或标签")
	}
}

func TestConflictsBlockAllWrites(t *testing.T) {
	for name, mutate := range map[string]func(*fakeGitHub){
		"主线推进":    func(s *fakeGitHub) { s.head = strings.Repeat("b", 40) },
		"标签冲突":    func(s *fakeGitHub) { s.tag = strings.Repeat("c", 40) },
		"标签消失":    func(s *fakeGitHub) { s.tag = "" },
		"清单冲突":    func(s *fakeGitHub) { s.release.Body = "" },
		"目标冲突":    func(s *fakeGitHub) { s.release.Target = "main" },
		"缺少草稿状态":  func(s *fakeGitHub) { s.release.Draft = nil },
		"缺少预发布状态": func(s *fakeGitHub) { s.release.Prerelease = nil },
		"缺少不可变状态": func(s *fakeGitHub) { s.release.Immutable = nil },
		"预发布版本":   func(s *fakeGitHub) { *s.release.Prerelease = true },
		"摘要冲突":    func(s *fakeGitHub) { s.assets[1].Digest = "sha256:" + strings.Repeat("0", 64) },
		"无摘要":     func(s *fakeGitHub) { s.assets[0].Digest = "" },
		"未完成":     func(s *fakeGitHub) { s.assets[1].State = "starter" },
		"大小冲突":    func(s *fakeGitHub) { s.assets[1].Size = 0 },
		"重复文件":    func(s *fakeGitHub) { s.assets[1] = s.assets[0] },
		"未知文件":    func(s *fakeGitHub) { s.assets[0].Name = "other" },
		"不可变":     func(s *fakeGitHub) { *s.release.Immutable = true },
	} {
		t.Run(name, func(t *testing.T) {
			s, g := fixtureGitHub(t, "")
			if err := reconcile(t.Context(), g.head, false, g.channel()); err != nil {
				t.Fatal(err)
			}
			s.writes = nil
			// 先制造一个需要补写的文件，再破坏其他现有内容。
			s.assets = s.assets[:6]
			mutate(s)
			g.plan.Existing = true
			if err := reconcile(t.Context(), g.plan.Revision, false, g.channel()); err == nil {
				t.Fatal("冲突未阻断发布")
			}
			s.expect()
		})
	}
}

func TestResumeHistoricalDraft(t *testing.T) {
	s, g := fixtureGitHub(t, "")
	s.tag = g.plan.Revision
	g.plan.Existing = true
	g.head = strings.Repeat("b", 40)
	s.head = g.head
	if err := reconcile(t.Context(), g.plan.Revision, false, g.channel()); err != nil {
		t.Fatal(err)
	}
	if len(s.writes) != 9 || s.writes[0] != "draft" || s.writes[8] != "publish" {
		t.Fatalf("历史恢复出现额外写入 %v", s.writes)
	}
}

func TestRejectInvalidDelivery(t *testing.T) {
	t.Setenv("GITHUB_EVENT_NAME", "workflow_dispatch")
	t.Setenv("GITHUB_REPOSITORY", "wcpe/mcbot")
	t.Setenv("GITHUB_REF", "refs/heads/main")
	t.Setenv("GITHUB_SHA", strings.Repeat("a", 40))
	t.Setenv("GH_TOKEN", "")
	p := releasePlan{Revision: os.Getenv("GITHUB_SHA"), Version: "v1.0.0"}
	for _, key := range []string{"GITHUB_EVENT_NAME", "GITHUB_REPOSITORY", "GITHUB_REF", "GITHUB_SHA"} {
		t.Run(key, func(t *testing.T) {
			t.Setenv(key, "other")
			err := deliver(t.Context(), t.TempDir(), "publish", p)
			if err == nil || !strings.Contains(err.Error(), "手动工作流") {
				t.Fatalf("入口检查 %v", err)
			}
		})
	}
	for _, mode := range []string{"resume", "invalid"} {
		if err := deliver(t.Context(), t.TempDir(), mode, p); err == nil || !strings.Contains(err.Error(), "模式") {
			t.Fatalf("模式检查 %v", err)
		}
	}
	// 不允许向缺少已验证文件的目录授予发布能力。
	if err := deliver(t.Context(), t.TempDir(), "publish", p); err == nil || !os.IsNotExist(err) {
		t.Fatalf("未在核验时停止: %v", err)
	}
}
