// Package storage 提供私有对象存储的最小实现。
//
// 契约要求：附件签发单对象限时地址，客户端在有效期内 PUT 原始二进制；
// 下载必须重新验权且禁止共享缓存。本包用本地磁盘承载对象，
// 用 HMAC 签名承载限时地址，不依赖外部对象存储服务。
package storage

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ErrNotFound 表示对象不存在。
var ErrNotFound = errors.New("storage: object not found")

// ErrSignature 表示签名无效或已过期。
var ErrSignature = errors.New("storage: signature invalid or expired")

// Store 是私有对象存储。
type Store struct {
	root   string
	secret []byte
	// BaseURL 是签发地址的前缀，例如 https://api.example.com/storage
	baseURL string
}

// New 创建存储。root 为磁盘目录，secret 用于签发限时地址。
func New(root, baseURL string, secret []byte) (*Store, error) {
	if root == "" {
		return nil, errors.New("storage: root required")
	}
	if len(secret) == 0 {
		return nil, errors.New("storage: secret required")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, err
	}
	return &Store{root: root, secret: secret, baseURL: strings.TrimRight(baseURL, "/")}, nil
}

// path 返回对象在磁盘上的位置。
//
// 键允许用「/」分层（附件为 att/<book>/<id>，导出为 export/<book>/<id>），
// 但必须归一化后仍落在 root 之内：拒绝绝对路径、返回上层的 .. 段与空键，
// 从而杜绝目录穿越。此前一律禁止「/」会让所有分层键写入失败。
func (s *Store) path(key string) (string, error) {
	if key == "" || strings.HasPrefix(key, "/") || strings.HasPrefix(key, `\`) {
		return "", errors.New("storage: invalid key")
	}
	clean := path.Clean(strings.ReplaceAll(key, `\`, "/"))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", errors.New("storage: invalid key")
	}
	full := filepath.Join(s.root, filepath.FromSlash(clean))
	rel, err := filepath.Rel(s.root, full)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("storage: invalid key")
	}
	return full, nil
}

// Put 写入对象。
func (s *Store) Put(key string, r io.Reader) (int64, error) {
	p, err := s.path(key)
	if err != nil {
		return 0, err
	}
	// 分层键（att/<book>/<id>、export/<book>/<id>）的父目录需要先建出来。
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	n, err := io.Copy(f, r)
	if err != nil {
		return n, err
	}
	return n, f.Sync()
}

// Open 打开对象供读取。
func (s *Store) Open(key string) (*os.File, error) {
	p, err := s.path(key)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(p)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return f, nil
}

// Size 返回对象字节数。
func (s *Store) Size(key string) (int64, error) {
	p, err := s.path(key)
	if err != nil {
		return 0, err
	}
	st, err := os.Stat(p)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, ErrNotFound
		}
		return 0, err
	}
	return st.Size(), nil
}

// Delete 删除对象。对象不存在不算错误。
func (s *Store) Delete(key string) error {
	p, err := s.path(key)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// sign 计算对象、动作与过期时间的签名。
func (s *Store) sign(key, action string, exp int64) string {
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(key))
	mac.Write([]byte{0})
	mac.Write([]byte(action))
	mac.Write([]byte{0})
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return hex.EncodeToString(mac.Sum(nil))
}

// SignedURL 签发单对象限时地址。action 取 put 或 get。
func (s *Store) SignedURL(key, action string, ttl time.Duration) (string, time.Time) {
	exp := time.Now().Add(ttl).UTC()
	sig := s.sign(key, action, exp.Unix())
	return fmt.Sprintf("%s/%s?action=%s&exp=%d&sig=%s",
		s.baseURL, key, action, exp.Unix(), sig), exp
}

// Verify 校验限时地址。校验通过返回对象键。
func (s *Store) Verify(key, action, expRaw, sig string) error {
	exp, err := strconv.ParseInt(expRaw, 10, 64)
	if err != nil {
		return ErrSignature
	}
	if time.Now().UTC().Unix() > exp {
		return ErrSignature
	}
	want := s.sign(key, action, exp)
	if !hmac.Equal([]byte(want), []byte(sig)) {
		return ErrSignature
	}
	return nil
}
