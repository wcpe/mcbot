package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 请求地址只由源码中的仓库标识和经过验证的版本、文件名构造。
type github struct {
	client              *http.Client
	api, uploads, token string
	dir, head           string
	plan                releasePlan
	files               []releaseFile
	tagged              bool
	release             githubRelease
}

type githubRelease struct {
	ID     int64
	Tag    string `json:"tag_name"`
	Target string `json:"target_commitish"`
	Body   string
	// 远端没有返回状态时不能将零值当成已公开、可写的正式版。
	Draft      *bool
	Prerelease *bool
	Immutable  *bool
}

type createTagRequest struct {
	Ref string `json:"ref"`
	SHA string `json:"sha"`
}

type createDraftRequest struct {
	Tag           string `json:"tag_name"`
	Target        string `json:"target_commitish"`
	Name          string `json:"name"`
	Draft         bool   `json:"draft"`
	GenerateNotes bool   `json:"generate_release_notes"`
	Body          string `json:"body"`
}

type publishDraftRequest struct {
	Draft      bool   `json:"draft"`
	MakeLatest string `json:"make_latest,omitempty"`
}

type githubAsset struct {
	Name, State, Digest string
	Size                int64
}

func newGitHub(token, dir, head string, p releasePlan, files []releaseFile) *github {
	repo := "/repos/" + strings.TrimPrefix(appModule, "github.com/")
	return &github{
		client: &http.Client{
			Timeout:       2 * time.Minute,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		api: "https://api.github.com" + repo, uploads: "https://uploads.github.com" + repo,
		token: token, dir: dir, head: head, plan: p, files: files,
	}
}

func (g *github) channel() channel {
	return channel{"GitHub Release", g.plan.Version, g.files, g.read, g.write}
}

// 仅在查询标签时允许 404。错误不回显认证头、请求体或远端错误正文。
func (g *github) request(ctx context.Context, method, path string, data, result any) (bool, error) {
	base, contentType := g.api, "application/json"
	var body io.Reader
	switch value := data.(type) {
	case nil:
	case []byte:
		base, contentType = g.uploads, "application/octet-stream"
		body = bytes.NewReader(value)
	default:
		b, err := json.Marshal(value)
		if err != nil {
			return false, err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, body)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+g.token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	if body != nil {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := g.client.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 && method == "GET" && strings.HasPrefix(path, "/git/ref/tags/") {
		return false, nil
	}
	want := http.StatusOK
	if method == "POST" {
		want = http.StatusCreated
	}
	if resp.StatusCode != want {
		return false, fmt.Errorf("GitHub %s %s 返回 HTTP %d", method, path, resp.StatusCode)
	}
	if result != nil {
		const limit = 16 << 20
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(raw) > limit {
			return false, fmt.Errorf("GitHub %s 响应不完整或过大", path)
		}
		if err := json.Unmarshal(raw, result); err != nil {
			return false, fmt.Errorf("解析 %s: %w", path, err)
		}
	}
	return true, nil
}

func (g *github) checkRef(ctx context.Context, ref, sha string) (bool, error) {
	var got struct {
		Ref    string
		Object struct{ Type, SHA string }
	}
	exists, err := g.request(ctx, "GET", "/git/ref/"+ref, nil, &got)
	if err != nil || !exists {
		return false, err
	}
	if got.Ref != "refs/"+ref || got.Object.Type != "commit" || got.Object.SHA != sha {
		return false, fmt.Errorf("%s 不是锁定的提交，停止发布", ref)
	}
	return true, nil
}

// 通过列表查找草稿和已发布版本，避免在标签已创建、草稿尚未公开时重复创建。
func (g *github) findRelease(ctx context.Context) (githubRelease, error) {
	var found githubRelease
	for page := 1; ; page++ {
		var releases []githubRelease
		path := fmt.Sprintf("/releases?per_page=100&page=%d", page)
		if _, err := g.request(ctx, "GET", path, nil, &releases); err != nil {
			return found, err
		}
		if releases == nil {
			return found, fmt.Errorf("无法确认已有 Release 列表")
		}
		for _, r := range releases {
			if r.Tag == g.plan.Version {
				if r.ID <= 0 || found.ID != 0 {
					return found, fmt.Errorf("同名 Release 记录无效或不唯一")
				}
				found = r
			}
		}
		if len(releases) < 100 {
			return found, nil
		}
	}
}

func (g *github) marker() string {
	return fmt.Sprintf("<!-- mcbot %s manifest-sha256=%s -->", g.plan.Revision, g.files[0].SHA256)
}

func (g *github) validateRelease(r githubRelease) error {
	if r.Draft == nil || r.Prerelease == nil || r.Immutable == nil {
		return fmt.Errorf("Release 状态不完整，无法确定是否允许写入")
	}
	if r.ID <= 0 || r.Tag != g.plan.Version || *r.Prerelease || r.Target != g.plan.Revision || !strings.HasPrefix(r.Body, g.marker()) {
		return fmt.Errorf("Release 版本、目标提交或原清单摘要不符")
	}
	if *r.Draft && *r.Immutable {
		return fmt.Errorf("无法修改不可变的 Release 草稿")
	}
	return nil
}

func (g *github) read(ctx context.Context) (inventory, error) {
	var state inventory
	if _, err := g.checkRef(ctx, "heads/main", g.head); err != nil {
		return state, err
	}
	tagged, err := g.checkRef(ctx, "tags/"+g.plan.Version, g.plan.Revision)
	if err != nil {
		return state, err
	}
	if !tagged && (g.plan.Existing || g.tagged) {
		return state, fmt.Errorf("原标签已消失，拒绝重建")
	}
	r, err := g.findRelease(ctx)
	if err != nil {
		return state, err
	}
	if g.release.ID != 0 && g.release.ID != r.ID {
		return state, fmt.Errorf("Release 在核验期间发生变化")
	}
	g.tagged, g.release = tagged, r
	if tagged {
		state.Revision = g.plan.Revision
	}
	if r.ID == 0 {
		return state, nil
	}
	if !tagged {
		return state, fmt.Errorf("Release 缺少对应标签")
	}
	if err := g.validateRelease(r); err != nil {
		return state, err
	}
	var assets []githubAsset
	if _, err := g.request(ctx, "GET", fmt.Sprintf("/releases/%d/assets?per_page=100", r.ID), nil, &assets); err != nil {
		return state, err
	}
	if assets == nil || len(assets) > len(g.files) {
		return state, fmt.Errorf("无法确认完整的 Release 资产列表")
	}
	for _, a := range assets {
		if a.State != "uploaded" || !strings.HasPrefix(a.Digest, "sha256:") {
			return state, fmt.Errorf("已存在未完成或缺失摘要的文件，停止恢复")
		}
		state.Files = append(state.Files, releaseFile{a.Name, a.Size, strings.TrimPrefix(a.Digest, "sha256:")})
	}
	if *r.Immutable && len(state.Files) != len(g.files) {
		return state, fmt.Errorf("不可变 Release 缺少资产，无法补写")
	}
	state.Published = !*r.Draft
	return state, nil
}

func (g *github) upload(ctx context.Context, f releaseFile) error {
	raw, err := os.ReadFile(filepath.Join(g.dir, f.Name))
	if err != nil {
		return err
	}
	// 只上传刚刚校验过的字节，避免检查后重新打开文件造成内容变化。
	if int64(len(raw)) != f.Size || hashBytes(raw) != f.SHA256 {
		return fmt.Errorf("%s 在上传前发生变化", f.Name)
	}
	var a githubAsset
	path := fmt.Sprintf("/releases/%d/assets?name=%s", g.release.ID, url.QueryEscape(f.Name))
	if _, err := g.request(ctx, "POST", path, raw, &a); err != nil {
		return err
	}
	if a.Name != f.Name || a.State != "uploaded" || a.Size != f.Size || a.Digest != "sha256:"+f.SHA256 {
		return fmt.Errorf("上传 %s 后服务端未确认相同的内容", f.Name)
	}
	fmt.Printf("- 已上传并核对 %s\n", f.Name)
	return nil
}

func (g *github) write(ctx context.Context, pending []releaseFile) error {
	if _, err := g.checkRef(ctx, "heads/main", g.head); err != nil {
		return err
	}
	if !g.tagged {
		tag := createTagRequest{Ref: "refs/tags/" + g.plan.Version, SHA: g.plan.Revision}
		if _, err := g.request(ctx, "POST", "/git/refs", tag, nil); err != nil {
			return err
		}
		g.tagged = true
		fmt.Printf("- 已创建 Go 标签 %s\n", g.plan.Version)
	}
	if ok, err := g.checkRef(ctx, "tags/"+g.plan.Version, g.plan.Revision); err != nil {
		return err
	} else if !ok {
		return fmt.Errorf("无法复核标签")
	}
	if g.release.ID == 0 {
		data := createDraftRequest{
			Tag: g.plan.Version, Target: g.plan.Revision, Name: g.plan.Version,
			Draft: true, GenerateNotes: true, Body: g.marker() + "\n\n",
		}
		if _, err := g.request(ctx, "POST", "/releases", data, &g.release); err != nil {
			return err
		}
		if err := g.validateRelease(g.release); err != nil {
			return err
		}
		if !*g.release.Draft {
			return fmt.Errorf("未能确认新建草稿")
		}
		fmt.Println("- 已建立带清单摘要的草稿")
	}
	for _, f := range pending {
		if err := g.upload(ctx, f); err != nil {
			return err
		}
	}
	if !*g.release.Draft {
		return nil
	}
	// 公开前重新读取标签、草稿和全部七个文件，禁止跳过复核直接发布。
	remaining, done, err := g.channel().check(ctx, g.plan.Revision)
	if err != nil {
		return fmt.Errorf("草稿在公开前未通过完整核验: %w", err)
	}
	if len(remaining) != 0 || done {
		return fmt.Errorf("草稿状态已变化或仍缺少 %d 项", len(remaining))
	}
	data := publishDraftRequest{Draft: false}
	if g.head != g.plan.Revision {
		data.MakeLatest = "false"
	}
	_, err = g.request(ctx, "PATCH", fmt.Sprintf("/releases/%d", g.release.ID), data, nil)
	return err
}
