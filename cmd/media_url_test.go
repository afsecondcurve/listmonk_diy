package main

import (
	"testing"

	"github.com/knadh/koanf/v2"
)

func TestLocalMediaURL(t *testing.T) {
	k := koanf.New(".")
	for key, value := range map[string]string{
		"app.root_url":                 "http://localhost:9000",
		"upload.provider":              "filesystem",
		"upload.filesystem.upload_uri": "/uploads/banners/",
	} {
		if err := k.Set(key, value); err != nil {
			t.Fatal(err)
		}
	}
	if got := initMediaStore(k).GetURL("demo.jpg"); got != "http://localhost:9000/uploads/banners/demo.jpg" {
		t.Errorf("unexpected media URL: %s", got)
	}
}
