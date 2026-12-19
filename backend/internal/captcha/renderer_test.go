package captcha

import (
	"bytes"
	"context"
	"encoding/base64"
	"image/png"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

func TestEasyCaptcha(t *testing.T) {
	if _, err := exec.LookPath("java"); err != nil {
		t.Skip("requires JDK 11+")
	}
	var r Renderer
	defer r.Close()
	if _, _, err := r.Render(context.Background(), "other"); err == nil || r.process != nil {
		t.Fatal("invalid mode started Java")
	}
	for _, tc := range []struct{ mode, pattern string }{{"normal", "^[a-zA-Z0-9]{4}$"}, {"arithmetic", "^[0-9]{1,2}$"}, {"chinese", "^[\\p{Han}]{3}$"}} {
		t.Run(tc.mode, func(t *testing.T) {
			answer, image, err := r.Render(context.Background(), tc.mode)
			if err == ErrFont && tc.mode == "chinese" {
				t.Skip("requires Chinese fonts")
			}
			if err != nil {
				t.Fatal(err)
			}
			if !regexp.MustCompile(tc.pattern).MatchString(answer) {
				t.Fatal("unexpected answer format")
			}
			data, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(image, "data:image/png;base64,"))
			if err != nil {
				t.Fatal(err)
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil || img.Bounds().Dx() != 320 || img.Bounds().Dy() != 108 {
				t.Fatal("invalid PNG")
			}
		})
	}
}
