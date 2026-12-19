package httpapi

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
)

var backupZone = time.FixedZone("Asia/Shanghai", 8*3600)

type backupSettings struct {
	Enabled   bool   `json:"enabled"`
	Recipient string `json:"recipient"`
	SendAt    string `json:"send_at"`
	Version   int64  `json:"version"`
}

type backupView struct {
	backupSettings
	Next      *time.Time `json:"next_run_at"`
	Last      *time.Time `json:"last_attempt_at"`
	Sent      *time.Time `json:"last_sent_at"`
	Error     string     `json:"last_error"`
	Attempts  int        `json:"attempts"`
	Running   bool       `json:"running"`
	SMTPReady bool       `json:"smtp_ready"`
}

func nextBackup(now time.Time, clock string) time.Time {
	hm, _ := time.Parse("15:04", clock)
	y, m, d := now.In(backupZone).Date()
	next := time.Date(y, m, d, hm.Hour(), hm.Minute(), 0, 0, backupZone)
	if !next.After(now) {
		next = next.AddDate(0, 0, 1)
	}
	return next
}

func smtpReady(c signup) bool {
	_, err := service.NormalizeEmail(c.From)
	return err == nil && c.Host != "" && (c.Username == "" || c.Password != "")
}

func backupPassword() string {
	if pass := os.Getenv("ST_BACKUP_PASSWORD"); pass != "" {
		return pass
	}
	return os.Getenv("ST_SETTINGS_KEY")
}

func (s *Server) backupConfig(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	c, err := s.readSignup(ctx)
	if err != nil {
		return nil, unavailable()
	}
	ready := smtpReady(c)
	if r.Method == http.MethodPut {
		var in backupSettings
		if e := decodeJSON(r, &in); e != nil {
			return nil, e
		}
		in.Recipient = strings.TrimSpace(in.Recipient)
		if in.Recipient != "" || in.Enabled {
			email, e := service.NormalizeEmail(in.Recipient)
			if e != nil || strings.ContainsAny(email, "\r\n") {
				return nil, invalid("请填写一个有效的备份收件邮箱")
			}
			in.Recipient = email
		}
		if _, err := time.Parse("15:04", in.SendAt); err != nil || len(in.SendAt) != 5 {
			return nil, invalid("请用 24 小时制选择每天的发送时间")
		}
		var next *time.Time
		if in.Enabled {
			if !ready {
				return nil, invalid("请先在「注册与验证」中配置 SMTP 主机、账号和发件邮箱")
			}
			if _, err := exec.LookPath("pg_dump"); err != nil {
				return nil, invalid("服务器未安装 pg_dump，请检查部署环境")
			}
			if len(backupPassword()) < 32 {
				return nil, invalid("请在服务器配置至少 32 字节的 ST_BACKUP_PASSWORD 或 ST_SETTINGS_KEY")
			}
			t := nextBackup(time.Now(), in.SendAt)
			next = &t
		}
		res, err := s.DB.ExecContext(ctx, `UPDATE email_backup SET enabled=$1, recipient=$2, send_at=$3,
			next_run_at=$4, last_error='', attempts=0, lease_until=NULL, version=version+1
			WHERE id=1 AND version=$5 AND (lease_until IS NULL OR lease_until<=now())`,
			in.Enabled, in.Recipient, in.SendAt, next, in.Version)
		if err != nil {
			return nil, unavailable()
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return nil, invalid("备份正在发送或配置已更新，请稍后刷新")
		}
	}
	v := backupView{SMTPReady: ready}
	err = s.DB.QueryRowContext(ctx, `SELECT enabled,recipient,send_at,version,next_run_at,last_attempt_at,last_sent_at,
		last_error,attempts,COALESCE(lease_until>now(),false) FROM email_backup WHERE id=1`).Scan(
		&v.Enabled, &v.Recipient, &v.SendAt, &v.Version, &v.Next, &v.Last, &v.Sent, &v.Error, &v.Attempts, &v.Running)
	if err != nil {
		return nil, unavailable()
	}
	return v, nil
}

// 手动发送沿用已保存的收件人，不能通过请求临时改投其他邮箱。
func (s *Server) queueBackup(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	var in struct {
		Version int64 `json:"version"`
	}
	if e := decodeJSON(r, &in); e != nil {
		return nil, e
	}
	res, err := s.DB.ExecContext(r.Context(), `UPDATE email_backup SET next_run_at=now(),attempts=0,last_error=''
		WHERE id=1 AND enabled AND version=$1 AND next_run_at>now()
		AND (lease_until IS NULL OR lease_until<=now())
		AND (last_attempt_at IS NULL OR last_attempt_at<=now()-interval '60 seconds')`, in.Version)
	if err != nil {
		return nil, unavailable()
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil, invalid("请先保存并启用备份，发送间隔至少 60 秒，已排队的任务无需重复提交")
	}
	return result{"queued": true}, nil
}

func (s *Server) RunEmailBackups(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		if err := s.runDueBackup(ctx); err != nil && ctx.Err() == nil {
			log.Print("[backup] 无法更新邮件备份状态，请检查数据库和迁移")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *Server) runDueBackup(ctx context.Context) error {
	// 恢复数据库后备份表为空，禁止沿用旧的收件人自动发信。
	if _, err := s.DB.ExecContext(ctx, `INSERT INTO email_backup(id) VALUES (1) ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	var to, clock string
	var attempt int
	var lease time.Time
	err := s.DB.QueryRowContext(ctx, `UPDATE email_backup SET last_attempt_at=now(),attempts=attempts+1,
		lease_until=now()+interval '5 minutes',last_error=''
		WHERE id=1 AND enabled AND next_run_at<=now() AND (lease_until IS NULL OR lease_until<=now())
		RETURNING recipient,send_at,attempts,lease_until`).Scan(&to, &clock, &attempt, &lease)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	job, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	message := s.sendBackup(job, to)
	now := time.Now()
	next := nextBackup(now, clock)
	if message != "" && attempt < 3 && now.Add(15*time.Minute).Before(next) {
		next = now.Add(15 * time.Minute)
	} else {
		attempt = 0
	}
	if message != "" {
		log.Print("[backup] ", message)
	}
	finish, done := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer done()
	_, err = s.DB.ExecContext(finish, `UPDATE email_backup SET lease_until=NULL, last_error=$1,
		last_sent_at=CASE WHEN $1='' THEN now() ELSE last_sent_at END, attempts=$2,next_run_at=$3
		WHERE id=1 AND lease_until=$4`, message, attempt, next, lease)
	return err
}

func (s *Server) sendBackup(ctx context.Context, to string) string {
	c, err := s.readSignup(ctx)
	if err != nil || !smtpReady(c) {
		return "SMTP 设置不完整，请检查发件邮箱和授权码"
	}
	if _, e := service.NormalizeEmail(to); e != nil {
		return "备份收件邮箱无效"
	}
	archive, err := s.backupArchive(ctx)
	if errors.Is(err, errBackupSize) {
		return "备份附件超过 16 MiB，请改用服务器备份"
	}
	if err != nil {
		return "生成备份失败，请检查 pg_dump、加密密钥和账本附件"
	}
	now := time.Now().In(backupZone)
	err = deliverSMTP(ctx, c, to, 90*time.Second, func(w io.Writer) error {
		return writeBackupMail(w, c.From, to, archive, now)
	})
	if err != nil {
		return "投递失败，请检查 SMTP、收件地址及邮箱附件大小限制"
	}
	return ""
}
