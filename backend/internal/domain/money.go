// Package domain 存放与存储无关的账务规则：金额、时区、账期、贷款与分摊算法。
// 所有金额单位为人民币分，使用 int64。财务计算一律在此完成，禁止散落在 HTTP 层。
package domain

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// MaxSafeMinor 是 JSON 安全整数范围内允许的最大单笔金额（分）。
// 超出范围必须返回 422 AMOUNT_OUT_OF_RANGE，不得截断。
const MaxSafeMinor int64 = 9007199254740991

var (
	// ErrAmountOutOfRange 表示金额超出安全范围或为非法值。
	ErrAmountOutOfRange = errors.New("amount out of range")
	// ErrAmountInvalid 表示金额格式无法解析为分。
	ErrAmountInvalid = errors.New("amount invalid")
	// ErrFractionTooLong 表示小数位超过两位。
	ErrFractionTooLong = errors.New("fraction longer than two digits")
)

// ParseYuanToMinor 把十进制元字符串解析为分。
// 超过两位小数返回 ErrFractionTooLong，不做静默截断（笔记 02「数字使用十进制字符串解析为分」）。
func ParseYuanToMinor(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, ErrAmountInvalid
	}
	neg := false
	switch s[0] {
	case '-':
		neg, s = true, s[1:]
	case '+':
		s = s[1:]
	}
	// 去掉千分位与货币符号
	s = strings.ReplaceAll(s, ",", "")
	s = strings.ReplaceAll(s, "¥", "")
	s = strings.ReplaceAll(s, "￥", "")
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, ErrAmountInvalid
	}
	intPart, fracPart := s, ""
	if i := strings.IndexByte(s, '.'); i >= 0 {
		intPart, fracPart = s[:i], s[i+1:]
	}
	if intPart == "" {
		intPart = "0"
	}
	if len(fracPart) > 2 {
		return 0, ErrFractionTooLong
	}
	for _, r := range intPart {
		if r < '0' || r > '9' {
			return 0, ErrAmountInvalid
		}
	}
	for _, r := range fracPart {
		if r < '0' || r > '9' {
			return 0, ErrAmountInvalid
		}
	}
	if len(intPart) > 15 {
		return 0, ErrAmountOutOfRange
	}
	whole, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil {
		return 0, ErrAmountOutOfRange
	}
	frac := int64(0)
	if fracPart != "" {
		padded := fracPart + strings.Repeat("0", 2-len(fracPart))
		v, err := strconv.ParseInt(padded, 10, 64)
		if err != nil {
			return 0, ErrAmountInvalid
		}
		frac = v
	}
	if whole > MaxSafeMinor/100 {
		return 0, ErrAmountOutOfRange
	}
	total := whole*100 + frac
	if total > MaxSafeMinor {
		return 0, ErrAmountOutOfRange
	}
	if neg {
		total = -total
	}
	return total, nil
}

// MinorToYuanString 把分格式化为带两位小数的元字符串，用于展示与导出。
func MinorToYuanString(minor int64) string {
	neg := minor < 0
	if neg {
		minor = -minor
	}
	s := fmt.Sprintf("%d.%02d", minor/100, minor%100)
	if neg {
		return "-" + s
	}
	return s
}

// ValidateMinor 校验单笔金额是否在安全范围内。
// 单笔金额必须为正（方向由 kind 决定），但余额与变化量可负，因此单独提供绝对值校验。
func ValidateMinor(minor int64) error {
	if minor > MaxSafeMinor || minor < -MaxSafeMinor {
		return ErrAmountOutOfRange
	}
	return nil
}

// ValidatePositiveAmount 校验单笔金额：必须为正且在安全范围内。
func ValidatePositiveAmount(minor int64) error {
	if minor <= 0 {
		return ErrAmountInvalid
	}
	return ValidateMinor(minor)
}

// remItem 记录一份额的小数余量，用于均分的尾差分配。
type remItem struct {
	idx  int
	frac int64 // 余量分子，范围 [0, wsum)
}

// SplitEqual 把总额按权重均分到各份额（单位分）。
//
// 规则（笔记 03「均分」与 API 文档「共同账本」）：
//  1. 先按整数分摊基础份额；
//  2. 剩余分按小数余量从大到小分配；
//  3. 余量相同优先付款人（payerIndex），仍相同按稳定成员次序。
//
// 权重以整数表示（如 60/40），避免浮点误差。返回的各份额合计恒等于 total。
func SplitEqual(total int64, weights []int64, payerIndex int) []int64 {
	n := len(weights)
	if n == 0 {
		return nil
	}
	out := make([]int64, n)
	var wsum int64
	for _, w := range weights {
		wsum += w
	}
	if wsum <= 0 {
		// 权重全为 0 时退化为等权
		weights = make([]int64, n)
		for i := range weights {
			weights[i] = 1
		}
		wsum = int64(n)
	}
	rems := make([]remItem, n)
	var allocated int64
	for i, w := range weights {
		num := total * w // 可能在极端大额时溢出，调用方已限制金额范围
		out[i] = num / wsum
		allocated += out[i]
		rems[i] = remItem{idx: i, frac: num % wsum}
		if num%wsum < 0 {
			// 负总额（退款冲回）时余量为负，统一取正余量便于排序
			rems[i].frac = -((-num) % wsum)
		}
	}
	leftover := total - allocated
	if leftover == 0 {
		return out
	}
	// 余量从大到小；平局优先付款人，再按稳定次序
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	sortRems(order, rems, payerIndex)
	step := int64(1)
	if leftover < 0 {
		step = -1
	}
	for i := int64(0); i < int64(abs64(leftover)); i++ {
		out[order[int(i)%n]] += step
	}
	return out
}

func sortRems(order []int, rems []remItem, payerIndex int) {
	// 简单插入排序：成员数不超过两人，n 很小
	for i := 1; i < len(order); i++ {
		for j := i; j > 0; j-- {
			a, b := order[j-1], order[j]
			ra, rb := rems[a].frac, rems[b].frac
			less := false
			switch {
			case rb > ra:
				less = true
			case rb == ra:
				// 平局优先付款人
				if b == payerIndex && a != payerIndex {
					less = true
				}
				// 否则保持稳定次序（a 在前）
			}
			if !less {
				break
			}
			order[j-1], order[j] = order[j], order[j-1]
		}
	}
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// RoundHalfUpDiv 计算 round(a / b)，四舍五入到整数。b 必须为正。
// 用于月均等额本息月供与逐期利息的最后取整。
func RoundHalfUpDiv(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	neg := false
	if a < 0 {
		neg, a = true, -a
	}
	q := a / b
	r := a % b
	if r*2 >= b {
		q++
	}
	if neg {
		return -q
	}
	return q
}

// CeilDiv 向上取整除法，用于「每期需要 R = ceil(G / N)」。
func CeilDiv(a, b int64) int64 {
	if b == 0 {
		return 0
	}
	neg := a < 0
	if neg {
		a = -a
	}
	q := a / b
	if a%b != 0 {
		q++
	}
	if neg {
		return -q
	}
	return q
}

// SafeAdd 在可能溢出时返回错误，供汇总使用。
func SafeAdd(a, b int64) (int64, error) {
	if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
		return 0, ErrAmountOutOfRange
	}
	return a + b, nil
}
