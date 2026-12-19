package httpapi

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/2892862085/SwiftTally-app/backend/internal/cache"
	"github.com/2892862085/SwiftTally-app/backend/internal/captcha"
	"github.com/2892862085/SwiftTally-app/backend/internal/domain"
	"github.com/2892862085/SwiftTally-app/backend/internal/service"
)

// Bind a short answer to one challenge and the exact policy that issued it.
func puzzleDigest(key []byte, c signup, id, answer string) string {
	answer = strings.TrimSpace(answer)
	if c.PictureType == "normal" {
		answer = strings.ToLower(answer)
	}
	mac := hmac.New(sha256.New, key)
	for _, s := range []string{"signup-puzzle", strconv.FormatInt(c.Version, 10), c.PictureType, id, answer} {
		mac.Write([]byte(s))
		mac.Write([]byte{0})
	}
	return hex.EncodeToString(mac.Sum(nil))
}

func (s *Server) previewPuzzle(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	mode := r.URL.Query().Get("type")
	if !captcha.Valid(mode) {
		return nil, invalid("请选择普通、算术或中文验证码")
	}
	_, image, err := s.Captcha.Render(r.Context(), mode)
	if err == captcha.ErrFont {
		return nil, invalid("无法显示中文，请在 API 服务器安装简体中文字体")
	}
	if err != nil {
		return nil, invalid("无法生成图片，请检查 API 服务器的 JDK 和字体配置")
	}
	return result{"type": mode, "image": image}, nil
}

func (s *Server) puzzle(r *http.Request, _ *service.ActiveSession) (any, *domain.AppError) {
	ctx := r.Context()
	c, err := s.readSignup(ctx)
	if err != nil {
		return nil, unavailable()
	}
	if !c.Email || !c.Picture {
		return nil, invalid("图片验证未启用")
	}
	if e := s.rateSignup(r, "image", 80); e != nil {
		return nil, e
	}
	key, err := appKey()
	if err != nil {
		return nil, unavailable()
	}
	answer, image, err := s.Captcha.Render(ctx, c.PictureType)
	if err != nil {
		return nil, unavailable()
	}
	id := rand.Text()
	digest := puzzleDigest(key, c, id, answer)
	// 优先写 Redis（自带过期，淘汰主库写入）；失败则回退主库，功能不受影响。
	if s.Cache != nil && s.Cache.Enabled() {
		if err := s.Cache.Set(ctx, puzzleKey(id), digest, 3*time.Minute); err == nil {
			return result{"id": id, "type": c.PictureType, "image": image}, nil
		}
		log.Printf("[cache] 图形验证码写入 Redis 失败，回退主库：%v", err)
	}
	if _, err = s.DB.ExecContext(ctx, "INSERT INTO signup_puzzles(id,answer_digest,expires_at) VALUES($1,$2,now()+interval '3 minutes')", id, digest); err != nil {
		return nil, unavailable()
	}
	return result{"id": id, "type": c.PictureType, "image": image}, nil
}

// puzzleKey 返回图形验证码在 Redis 中的键。
func puzzleKey(id string) string { return "st:puzzle:" + id }

func (s *Server) consumePuzzle(ctx context.Context, c signup, id, answer string) *domain.AppError {
	key, err := appKey()
	if err != nil {
		return unavailable()
	}
	var expected string
	// Redis 的 GetDel 与主库 DELETE ... RETURNING 语义一致：原子取出即失效，
	// 同一个验证码不会被并发消费两次。
	if s.Cache != nil && s.Cache.Enabled() {
		v, e := s.Cache.Take(ctx, puzzleKey(id))
		if e == nil {
			if !hmac.Equal([]byte(v), []byte(puzzleDigest(key, c, id, answer))) {
				return invalid("图形验证码有误或已过期，请输入新图中的答案")
			}
			return nil
		}
		if !errors.Is(e, cache.ErrMiss) {
			log.Printf("[cache] 读取图形验证码失败，回退主库：%v", e)
		}
		// 键不在 Redis（可能写在主库或已过期），继续查主库
	}
	err = s.DB.QueryRowContext(ctx, "DELETE FROM signup_puzzles WHERE id=$1 AND expires_at>now() RETURNING answer_digest", id).Scan(&expected)
	if err != nil && err != sql.ErrNoRows {
		return unavailable()
	}
	if err != nil || !hmac.Equal([]byte(expected), []byte(puzzleDigest(key, c, id, answer))) {
		return invalid("图形验证码有误或已过期，请输入新图中的答案")
	}
	return nil
}
