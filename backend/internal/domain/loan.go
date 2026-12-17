package domain

import (
	"errors"
	"fmt"
	"math/big"
	"time"
)

// 还款方式。契约要求四种：先息后本、等额本金、等额本息、自定义。
const (
	MethodInterestFirst = "interest_first" // 先息后本：前 n-1 期本金为零，末期还清
	MethodEqualPrincipal = "equal_principal" // 等额本金（等本）
	MethodEqualPayment  = "equal_payment"  // 等额本息
	MethodCustom        = "custom"         // 自定义还款表
)

var (
	// ErrLoanMethodUnknown 表示还款方式不在契约枚举内。
	ErrLoanMethodUnknown = errors.New("unknown loan method")
	// ErrLoanTermInvalid 表示期数非法。
	ErrLoanTermInvalid = errors.New("loan term must be positive")
	// ErrLoanRateInvalid 表示利率文本无法解析。
	ErrLoanRateInvalid = errors.New("loan rate invalid")
	// ErrLoanScheduleMismatch 表示自定义还款表与本金不一致。
	ErrLoanScheduleMismatch = errors.New("custom schedule does not match principal")
)

// Rate 是高精度十进制年利率。6% 以 "0.06" 传入，不使用 float64 参与账务计算。
type Rate struct {
	// num/den 表示精确小数，den 为 10 的幂。
	num *big.Int
	den *big.Int
}

// ParseRate 解析年利率小数文本，例如 "0.06" 表示 6%。
// 只接受十进制数字与可选小数点，拒绝科学计数法与空串。
func ParseRate(s string) (Rate, error) {
	if s == "" {
		return Rate{}, ErrLoanRateInvalid
	}
	neg := false
	switch s[0] {
	case '-':
		neg, s = true, s[1:]
	case '+':
		s = s[1:]
	}
	intPart, fracPart := s, ""
	if i := indexByte(s, '.'); i >= 0 {
		intPart, fracPart = s[:i], s[i+1:]
	}
	if intPart == "" && fracPart == "" {
		return Rate{}, ErrLoanRateInvalid
	}
	for _, r := range intPart + fracPart {
		if r < '0' || r > '9' {
			return Rate{}, ErrLoanRateInvalid
		}
	}
	if len(fracPart) > 12 {
		return Rate{}, ErrLoanRateInvalid
	}
	digits := intPart + fracPart
	if digits == "" {
		digits = "0"
	}
	num, ok := new(big.Int).SetString(digits, 10)
	if !ok {
		return Rate{}, ErrLoanRateInvalid
	}
	if neg {
		num.Neg(num)
	}
	den := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(len(fracPart))), nil)
	return Rate{num: num, den: den}, nil
}

func indexByte(s string, b byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == b {
			return i
		}
	}
	return -1
}

// IsZero 判断利率是否为零。零利率时等额本息退化为本金均分。
func (r Rate) IsZero() bool {
	return r.num == nil || r.num.Sign() == 0
}

// String 返回规范化的十进制文本，便于回显与审计。
func (r Rate) String() string {
	if r.num == nil {
		return "0"
	}
	// 保持传入精度，去掉尾随零
	s := new(big.Rat).SetFrac(r.num, r.den).FloatString(12)
	for len(s) > 1 && s[len(s)-1] == '0' && s[len(s)-2] != '.' {
		s = s[:len(s)-1]
	}
	return s
}

// monthlyInterest 计算当期利息 = 本金 × 月利率，四舍五入到分。
// 调用方须先经 annualToMonthly 换算；此处的 r 已是月利率。
func (r Rate) monthlyInterest(principal int64) int64 {
	if r.IsZero() || principal == 0 {
		return 0
	}
	// interest = principal * num / den
	num := new(big.Int).Mul(big.NewInt(principal), r.num)
	den := new(big.Int).Set(r.den)
	// 四舍五入：q = (2*num + den) / (2*den)
	twiceNum := new(big.Int).Mul(num, big.NewInt(2))
	twiceNum.Add(twiceNum, den)
	twiceDen := new(big.Int).Mul(den, big.NewInt(2))
	q := new(big.Int).Quo(twiceNum, twiceDen)
	return q.Int64()
}

// equalPayment 计算等额本息月供 M = P × r ÷ (1 − (1+r)^(-n))，四舍五入到分。
// r 为月利率（精确有理数）。零利率时按本金均分返回 ceil(P/n)。
func equalPayment(principal int64, monthly Rate, n int64) int64 {
	if n <= 0 {
		return 0
	}
	if monthly.IsZero() {
		return CeilDiv(principal, n)
	}
	// 用有理数精确计算：(1+r)^n
	onePlusR := new(big.Rat).Add(big.NewRat(1, 1), new(big.Rat).SetFrac(monthly.num, monthly.den))
	pow := ratPow(onePlusR, n)
	// denom = 1 - 1/(1+r)^n
	inv := new(big.Rat).Inv(pow)
	denom := new(big.Rat).Sub(big.NewRat(1, 1), inv)
	if denom.Sign() == 0 {
		return CeilDiv(principal, n)
	}
	// M = P * r / denom
	rRat := new(big.Rat).SetFrac(monthly.num, monthly.den)
	m := new(big.Rat).Mul(big.NewRat(principal, 1), rRat)
	m.Quo(m, denom)
	// 四舍五入到分
	return ratRoundToInt(m)
}

// ratPow 计算有理数的整数次幂，使用快速幂保持精确。
func ratPow(base *big.Rat, exp int64) *big.Rat {
	result := big.NewRat(1, 1)
	b := new(big.Rat).Set(base)
	e := exp
	for e > 0 {
		if e&1 == 1 {
			result.Mul(result, b)
		}
		b.Mul(b, b)
		e >>= 1
	}
	return result
}

func ratRoundToInt(v *big.Rat) int64 {
	// 四舍五入：q = (2*num + den) / (2*den)
	num := new(big.Int).Mul(v.Num(), big.NewInt(2))
	num.Add(num, v.Denom())
	den := new(big.Int).Mul(v.Denom(), big.NewInt(2))
	q := new(big.Int).Quo(num, den)
	return q.Int64()
}

// LoanInput 是试算与激活共用的贷款输入。
type LoanInput struct {
	PrincipalMinor int64  // 贷款本金 P（分）
	AnnualRate     Rate   // 年利率
	TermMonths     int64  // 总期数 n
	Method         string // 还款方式
	FirstDueOn     time.Time // 首次还款日（本地 DATE）
}

// LoanRow 是还款表的一期。
type LoanRow struct {
	Sequence       int64  // 期号，从 1 开始
	DueOn          time.Time
	PrincipalMinor int64
	InterestMinor  int64
	FeeMinor       int64
	TotalMinor     int64  // 本金 + 利息 + 费用
	BalanceAfter   int64  // 本期还完后的剩余本金
}

// LoanSchedule 是完整的还款表。
type LoanSchedule struct {
	Rows            []LoanRow
	TotalPrincipal  int64
	TotalInterest   int64
	TotalFee        int64
	TotalPayment    int64
	FirstPayment    int64
	FinalPayment    int64
	FinalBalance    int64
}

// BuildLoanSchedule 按还款方式生成逐期还款表。
//
// 规则（笔记 14「计算方法」）：
//   - 金额使用整数分，逐期利息与等额本息月供四舍五入到分；
//   - 末期本金取全部剩余，期末本金不为负；
//   - 等额本金无法整除的几分钱由前几期各多承担 1 分；
//   - 逐期校验本金合计等于借款本金。
func BuildLoanSchedule(in LoanInput) (*LoanSchedule, error) {
	if in.TermMonths <= 0 {
		return nil, ErrLoanTermInvalid
	}
	if in.PrincipalMinor <= 0 {
		return nil, ErrAmountInvalid
	}
	if err := ValidateMinor(in.PrincipalMinor); err != nil {
		return nil, err
	}
	monthly, err := annualToMonthly(in.AnnualRate)
	if err != nil {
		return nil, err
	}
	n := in.TermMonths
	p := in.PrincipalMinor
	rows := make([]LoanRow, 0, n)
	balance := p

	switch in.Method {
	case MethodInterestFirst:
		// 前 n-1 期本金为零，末期还清
		for i := int64(1); i <= n; i++ {
			interest := monthly.monthlyInterest(balance)
			prin := int64(0)
			if i == n {
				prin = balance
			}
			balance -= prin
			rows = append(rows, LoanRow{
				Sequence: i, DueOn: addMonths(in.FirstDueOn, int(i-1)),
				PrincipalMinor: prin, InterestMinor: interest,
				TotalMinor: prin + interest, BalanceAfter: balance,
			})
		}

	case MethodEqualPrincipal:
		// 每期本金 P/n，无法整除的余数由前几期各多承担 1 分
		base := p / n
		extra := p - base*n // 余数分给前 extra 期各 1 分
		for i := int64(1); i <= n; i++ {
			prin := base
			if i <= extra {
				prin++
			}
			interest := monthly.monthlyInterest(balance)
			balance -= prin
			rows = append(rows, LoanRow{
				Sequence: i, DueOn: addMonths(in.FirstDueOn, int(i-1)),
				PrincipalMinor: prin, InterestMinor: interest,
				TotalMinor: prin + interest, BalanceAfter: balance,
			})
		}

	case MethodEqualPayment:
		m := equalPayment(p, monthly, n)
		for i := int64(1); i <= n; i++ {
			interest := monthly.monthlyInterest(balance)
			prin := m - interest
			if i == n || prin > balance {
				// 末期本金取全部剩余，补齐尾差
				prin = balance
			}
			if prin < 0 {
				prin = 0
			}
			balance -= prin
			rows = append(rows, LoanRow{
				Sequence: i, DueOn: addMonths(in.FirstDueOn, int(i-1)),
				PrincipalMinor: prin, InterestMinor: interest,
				TotalMinor: prin + interest, BalanceAfter: balance,
			})
		}

	case MethodCustom:
		return nil, fmt.Errorf("%w: custom schedule requires explicit rows", ErrLoanMethodUnknown)

	default:
		return nil, ErrLoanMethodUnknown
	}

	sched := &LoanSchedule{Rows: rows, FinalBalance: balance}
	for _, r := range rows {
		sched.TotalPrincipal += r.PrincipalMinor
		sched.TotalInterest += r.InterestMinor
		sched.TotalFee += r.FeeMinor
		sched.TotalPayment += r.TotalMinor
	}
	if len(rows) > 0 {
		sched.FirstPayment = rows[0].TotalMinor
		sched.FinalPayment = rows[len(rows)-1].TotalMinor
	}
	// 逐期校验：本金合计必须等于借款本金，期末余额必须为零
	if sched.TotalPrincipal != p {
		return nil, fmt.Errorf("loan schedule principal sum %d != principal %d", sched.TotalPrincipal, p)
	}
	if sched.FinalBalance != 0 {
		return nil, fmt.Errorf("loan schedule final balance %d != 0", sched.FinalBalance)
	}
	return sched, nil
}

// BuildCustomLoanSchedule 校验并采用自定义还款表。
// 本金合计必须等于贷款本金，期末余额必须为零。
func BuildCustomLoanSchedule(principal int64, rows []LoanRow) (*LoanSchedule, error) {
	if len(rows) == 0 {
		return nil, ErrLoanTermInvalid
	}
	sched := &LoanSchedule{Rows: rows}
	balance := principal
	for i := range rows {
		rows[i].Sequence = int64(i + 1)
		balance -= rows[i].PrincipalMinor
		if balance < 0 {
			return nil, ErrLoanScheduleMismatch
		}
		rows[i].BalanceAfter = balance
		rows[i].TotalMinor = rows[i].PrincipalMinor + rows[i].InterestMinor + rows[i].FeeMinor
		sched.TotalPrincipal += rows[i].PrincipalMinor
		sched.TotalInterest += rows[i].InterestMinor
		sched.TotalFee += rows[i].FeeMinor
		sched.TotalPayment += rows[i].TotalMinor
	}
	sched.FinalBalance = balance
	if sched.TotalPrincipal != principal {
		return nil, ErrLoanScheduleMismatch
	}
	if sched.FinalBalance != 0 {
		return nil, ErrLoanScheduleMismatch
	}
	sched.FirstPayment = rows[0].TotalMinor
	sched.FinalPayment = rows[len(rows)-1].TotalMinor
	return sched, nil
}

// annualToMonthly 把年利率换算为月利率（年利率 ÷ 12），保持精确有理数。
func annualToMonthly(annual Rate) (Rate, error) {
	if annual.num == nil {
		return Rate{num: big.NewInt(0), den: big.NewInt(1)}, nil
	}
	den := new(big.Int).Mul(annual.den, big.NewInt(12))
	return Rate{num: new(big.Int).Set(annual.num), den: den}, nil
}

// addMonths 按月推进日期，遇到短月取实际最后一日，次月恢复原锚点。
// 例：1 月 31 日 + 1 月 = 2 月 28 日；+ 2 月 = 3 月 31 日。
func addMonths(base time.Time, months int) time.Time {
	year, month, day := base.Date()
	targetMonth := time.Month(int(month) + months)
	first := time.Date(year, targetMonth, 1, 0, 0, 0, 0, base.Location())
	// 该月最后一天
	lastDay := daysInMonth(first.Year(), first.Month())
	if day > lastDay {
		day = lastDay
	}
	return time.Date(first.Year(), first.Month(), day, 0, 0, 0, 0, base.Location())
}

// daysInMonth 返回某年某月的天数。
func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}
