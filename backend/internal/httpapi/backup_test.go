package httpapi

import (
	"bytes"
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"net/mail"
	"strings"
	"testing"
	"time"
)

func TestBackupClock(t *testing.T) {
	// 19:00 UTC 为北京时间次日 03:00。
	now := time.Date(2026, 12, 31, 19, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		clock string
		wait  time.Duration
	}{
		{"03:01", time.Minute}, {"03:00", 24 * time.Hour}, {"02:59", 24*time.Hour - time.Minute},
	} {
		if d := nextBackup(now, tt.clock).Sub(now); d != tt.wait {
			t.Errorf("%s due in %v", tt.clock, d)
		}
	}
}

func TestBackupMailAttachment(t *testing.T) {
	content := bytes.Repeat([]byte{0, 0xff, 9, 13, 10, 46, 0}, 301)
	var b bytes.Buffer
	if err := writeBackupMail(&b, "sender@example.com", "qa@example.com", content, time.Date(2026, 12, 19, 3, 0, 0, 0, backupZone)); err != nil {
		t.Fatal(err)
	}
	msg, err := mail.ReadMessage(&b)
	if err != nil {
		t.Fatal(err)
	}
	if msg.Header.Get("To") != "qa@example.com" {
		t.Fatal("wrong recipient")
	}
	typ, params, err := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if err != nil || typ != "multipart/mixed" {
		t.Fatal("invalid MIME type")
	}
	r := multipart.NewReader(msg.Body, params["boundary"])
	if _, err = r.NextPart(); err != nil {
		t.Fatal(err)
	}
	part, err := r.NextPart()
	if err != nil {
		t.Fatal(err)
	}
	if part.FileName() != "SwiftTally-20261219-030000.zip.age" {
		t.Fatal("wrong attachment name")
	}
	data, err := io.ReadAll(base64.NewDecoder(base64.StdEncoding, part))
	if err != nil || !bytes.Equal(data, content) {
		t.Fatal("invalid attachment")
	}
	if _, err = r.NextPart(); err != io.EOF {
		t.Fatal("unexpected extra attachment")
	}
}

func TestBackupClaimAndRetry(t *testing.T) {
	db := registrationDB(t)
	s := &Server{DB: db}
	ctx := t.Context()
	// 无 SMTP 设置时任务应失败，且并发调度器只能领取一次。
	_, err := db.Exec(`UPDATE email_backup SET enabled=true,recipient='qa@example.com',next_run_at=now()-interval '2 hours',send_at=to_char((now() at time zone 'Asia/Shanghai')+ interval '1 hour','HH24:MI')`)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 3)
	for range 3 {
		go func() { done <- s.runDueBackup(ctx) }()
	}
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	var attempts int
	var detail string
	var retry bool
	if err := db.QueryRow(`SELECT attempts,last_error,next_run_at BETWEEN now()+interval '14 minutes' AND now()+interval '16 minutes' FROM email_backup`).Scan(&attempts, &detail, &retry); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || !retry || !strings.Contains(detail, "SMTP") {
		t.Fatalf("attempts=%d retry=%v detail=%s", attempts, retry, detail)
	}
	if _, err = db.Exec(`UPDATE email_backup SET attempts=2,next_run_at=now()-interval '1 minute'`); err != nil {
		t.Fatal(err)
	}
	if err = s.runDueBackup(ctx); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(`SELECT attempts,next_run_at > now()+interval '30 minutes' FROM email_backup`).Scan(&attempts, &retry); err != nil || attempts != 0 || !retry {
		t.Fatal("retry limit not applied", err)
	}
}
