package httpapi

import (
	"archive/zip"
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime/multipart"
	"net/textproto"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"time"

	"filippo.io/age"
)

const maxBackupBytes = 16 << 20

var errBackupSize = errors.New("backup exceeds attachment limit")

type backupBuffer struct {
	bytes.Buffer
	tooLarge bool
}

func (b *backupBuffer) Write(p []byte) (int, error) {
	if len(p) > maxBackupBytes-b.Len() {
		b.tooLarge = true
		return 0, errBackupSize
	}
	return b.Buffer.Write(p)
}

// pg_dump 和附件清单读取同一份数据库快照。数据库口令不传入命令行。
func dumpPostgres(ctx context.Context, out io.Writer, snapshot string) error {
	u, err := url.Parse(os.Getenv("ST_DB_DSN"))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return errors.New("invalid database URL")
	}
	pass, _ := u.User.Password()
	if u.User != nil {
		u.User = url.User(u.User.Username())
	}
	q := u.Query()
	if q.Has("password") {
		pass = q.Get("password")
		q.Del("password")
		u.RawQuery = q.Encode()
	}
	args := []string{"--no-password", "--no-owner", "--no-privileges", "--format=custom", "--snapshot=" + snapshot, "--dbname=" + u.String()}
	for _, table := range []string{"sessions", "login_challenges", "signup_codes", "signup_puzzles", "signup_limits", "agent_documents", "email_backup"} {
		args = append(args, "--exclude-table-data=public."+table)
	}
	cmd := exec.CommandContext(ctx, "pg_dump", args...)
	cmd.Env = os.Environ()
	if pass != "" {
		cmd.Env = append(cmd.Env, "PGPASSWORD="+pass)
	}
	cmd.Stdout = out
	return cmd.Run()
}

func (s *Server) backupArchive(ctx context.Context) ([]byte, error) {
	pass := backupPassword()
	if len(pass) < 32 {
		return nil, errors.New("backup key missing")
	}
	recipient, err := age.NewScryptRecipient(pass)
	if err != nil {
		return nil, err
	}
	var buf backupBuffer
	encrypted, err := age.Encrypt(&buf, recipient)
	if err != nil {
		return nil, err
	}
	archive := zip.NewWriter(encrypted)
	tx, err := s.DB.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var snapshot string
	if err := tx.QueryRowContext(ctx, "SELECT pg_export_snapshot()").Scan(&snapshot); err != nil {
		return nil, err
	}
	out, err := archive.CreateHeader(&zip.FileHeader{Name: "database.dump", Method: zip.Store, Modified: time.Now()})
	if err != nil {
		return nil, err
	}
	if err = dumpPostgres(ctx, out, snapshot); err != nil {
		if buf.tooLarge {
			return nil, errBackupSize
		}
		return nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT object_key FROM attachments WHERE state='ready' ORDER BY object_key`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			return nil, err
		}
		if s.Storage == nil || !strings.HasPrefix(key, "att/") || !fs.ValidPath(key) || strings.Contains(key, "\\") {
			return nil, errors.New("invalid attachment")
		}
		out, err := archive.CreateHeader(&zip.FileHeader{Name: key, Method: zip.Store, Modified: time.Now()})
		if err != nil {
			return nil, err
		}
		f, err := s.Storage.Open(key)
		if err != nil {
			return nil, err
		}
		_, err = io.Copy(out, f)
		f.Close()
		if err != nil {
			return nil, err
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	if err := encrypted.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeBackupMail(w io.Writer, from, to string, data []byte, now time.Time) error {
	msg := multipart.NewWriter(w)
	name := "SwiftTally-" + now.Format("20060102-150405") + ".zip.age"
	if _, err := fmt.Fprintf(w, "From: SwiftTally <%s>\r\nTo: %s\r\nDate: %s\r\nSubject: SwiftTally backup %s\r\nMIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=%q\r\n\r\n", from, to, now.Format(time.RFC1123Z), now.Format("2006-01-02"), msg.Boundary()); err != nil {
		return err
	}
	body, err := msg.CreatePart(textproto.MIMEHeader{"Content-Type": {"text/plain; charset=UTF-8"}, "Content-Transfer-Encoding": {"base64"}})
	if err != nil {
		return err
	}
	if err := mailBase64(body, []byte("爪爪记账的加密备份已生成。请妥善保管附件，使用部署时保存的备份口令和 age 解密。恢复步骤见项目 README。")); err != nil {
		return err
	}
	part, err := msg.CreatePart(textproto.MIMEHeader{
		"Content-Type":              {"application/octet-stream; name=\"" + name + "\""},
		"Content-Disposition":       {"attachment; filename=\"" + name + "\""},
		"Content-Transfer-Encoding": {"base64"},
	})
	if err != nil {
		return err
	}
	if err = mailBase64(part, data); err != nil {
		return err
	}
	return msg.Close()
}

func mailBase64(w io.Writer, data []byte) error {
	// MIME base64 每行最多 76 个字符。
	var line [78]byte
	for len(data) > 0 {
		n := min(len(data), 57)
		base64.StdEncoding.Encode(line[:], data[:n])
		length := base64.StdEncoding.EncodedLen(n)
		line[length], line[length+1] = '\r', '\n'
		if _, err := w.Write(line[:length+2]); err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}
