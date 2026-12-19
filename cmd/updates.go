package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"golang.org/x/mod/semver"
)

const (
	releaseRepo    = "afsecondcurve/listmonk_diy"
	updateCheckURL = "https://api.github.com/repos/" + releaseRepo + "/releases/latest"
)

type AppUpdate struct {
	Update struct {
		ReleaseVersion string `json:"release_version"`
		ReleaseDate    string `json:"release_date"`
		URL            string `json:"url"`
		Description    string `json:"description"`

		// This is computed and set locally based on the local version.
		IsNew bool `json:"is_new"`
	} `json:"update"`
	Messages []struct {
		Date        string `json:"date"`
		Title       string `json:"title"`
		Description string `json:"description"`
		URL         string `json:"url"`
		Priority    string `json:"priority"`
	} `json:"messages"`
}

// checkUpdates 给管理员预留 15 分钟关闭检查。只读取公开发布信息，不上传本机版本或配置。
func (a *App) checkUpdates(ctx context.Context, current string, interval time.Duration) {
	if !semver.IsValid(current) || current == "v0.0.0" {
		return
	}

	client := &http.Client{
		Timeout: 15 * time.Second,
		// 仓库转移后必须显式更新检查地址。
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	timer := time.NewTimer(15 * time.Minute)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}

		update, err := latestRelease(ctx, client, current)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			a.log.Printf("error checking GitHub releases: %v", err)
		} else {
			a.Lock()
			a.update = update
			a.Unlock()
		}
		timer.Reset(interval)
	}
}

func latestRelease(ctx context.Context, client *http.Client, current string) (*AppUpdate, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, updateCheckURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "listmonk_diy")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		// 尚未发布正式版本时，GitHub 返回 404。
		return nil, nil
	case http.StatusOK:
	default:
		return nil, fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}

	var release struct {
		Tag         string    `json:"tag_name"`
		PublishedAt time.Time `json:"published_at"`
		Draft       bool      `json:"draft"`
		Prerelease  bool      `json:"prerelease"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2<<20)).Decode(&release); err != nil {
		return nil, err
	}
	// nightly、测试版和不规范的标签不能触发正式版提醒。
	tag, _, _ := strings.Cut(release.Tag, "+")
	if release.Draft || release.Prerelease || !semver.IsValid(release.Tag) ||
		semver.Prerelease(release.Tag) != "" || semver.Canonical(release.Tag) != tag {
		return nil, nil
	}

	var out AppUpdate
	out.Update.ReleaseVersion = release.Tag
	if !release.PublishedAt.IsZero() {
		out.Update.ReleaseDate = release.PublishedAt.UTC().Format(time.DateOnly)
	}
	out.Update.URL = "https://github.com/" + releaseRepo + "/releases/tag/" + release.Tag
	out.Update.IsNew = semver.Compare(release.Tag, current) > 0
	return &out, nil
}
