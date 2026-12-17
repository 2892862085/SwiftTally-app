package domain

import (
	"testing"
	"time"
)

// 笔记 14「用同一笔贷款对比」与笔记 12「样例五」：
// 120,000 元、年利率 6%、24 期、首次还款 2027-01-08。
func mustRate(t *testing.T, s string) Rate {
	t.Helper()
	r, err := ParseRate(s)
	if err != nil {
		t.Fatalf("ParseRate(%q) 出错: %v", s, err)
	}
	return r
}

func baseInput(t *testing.T, method string) LoanInput {
	t.Helper()
	loc := time.FixedZone("CST", 8*3600)
	return LoanInput{
		PrincipalMinor: 12000000, // 120,000 元
		AnnualRate:     mustRate(t, "0.06"),
		TermMonths:     24,
		Method:         method,
		FirstDueOn:     time.Date(2027, 1, 8, 0, 0, 0, 0, loc),
	}
}

func TestEqualPrincipalSchedule(t *testing.T) {
	sched, err := BuildLoanSchedule(baseInput(t, MethodEqualPrincipal))
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	if len(sched.Rows) != 24 {
		t.Fatalf("期数 = %d, 期望 24", len(sched.Rows))
	}
	// 首月 5,600：本金 5,000 + 利息 600
	if got := sched.Rows[0].TotalMinor; got != 560000 {
		t.Errorf("首期月供 = %d 分, 期望 560000 (5,600 元)", got)
	}
	if got := sched.Rows[0].PrincipalMinor; got != 500000 {
		t.Errorf("首期本金 = %d 分, 期望 500000 (5,000 元)", got)
	}
	if got := sched.Rows[0].InterestMinor; got != 60000 {
		t.Errorf("首期利息 = %d 分, 期望 60000 (600 元)", got)
	}
	// 第二期 5,575
	if got := sched.Rows[1].TotalMinor; got != 557500 {
		t.Errorf("第二期月供 = %d 分, 期望 557500 (5,575 元)", got)
	}
	// 末期 5,025
	if got := sched.Rows[23].TotalMinor; got != 502500 {
		t.Errorf("末期月供 = %d 分, 期望 502500 (5,025 元)", got)
	}
	// 全期本息 127,500
	if got := sched.TotalPayment; got != 12750000 {
		t.Errorf("全期合计 = %d 分, 期望 12750000 (127,500 元)", got)
	}
	// 全期利息 7,500
	if got := sched.TotalInterest; got != 750000 {
		t.Errorf("全期利息 = %d 分, 期望 750000 (7,500 元)", got)
	}
	// 本金合计 = 120,000
	if got := sched.TotalPrincipal; got != 12000000 {
		t.Errorf("本金合计 = %d 分, 期望 12000000", got)
	}
	if sched.FinalBalance != 0 {
		t.Errorf("期末余额 = %d, 期望 0", sched.FinalBalance)
	}
}

// 2027 年到期合计 65,550（本金 60,000 + 利息 5,550）。
func TestEqualPrincipalYearTotals(t *testing.T) {
	sched, err := BuildLoanSchedule(baseInput(t, MethodEqualPrincipal))
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	var y2027, y2028 int64
	var y2027Principal, y2027Interest int64
	for _, r := range sched.Rows {
		switch r.DueOn.Year() {
		case 2027:
			y2027 += r.TotalMinor
			y2027Principal += r.PrincipalMinor
			y2027Interest += r.InterestMinor
		case 2028:
			y2028 += r.TotalMinor
		}
	}
	if y2027 != 6555000 {
		t.Errorf("2027 年合计 = %d 分, 期望 6555000 (65,550 元)", y2027)
	}
	if y2027Principal != 6000000 {
		t.Errorf("2027 年本金 = %d 分, 期望 6000000 (60,000 元)", y2027Principal)
	}
	if y2027Interest != 555000 {
		t.Errorf("2027 年利息 = %d 分, 期望 555000 (5,550 元)", y2027Interest)
	}
	if y2028 != 6195000 {
		t.Errorf("2028 年合计 = %d 分, 期望 6195000 (61,950 元)", y2028)
	}
	// 两年相加等于全期
	if y2027+y2028 != sched.TotalPayment {
		t.Errorf("2027+2028 = %d, 全期 = %d, 应相等", y2027+y2028, sched.TotalPayment)
	}
}

// 首期还完后剩余本金 115,000。
func TestEqualPrincipalBalanceAfterFirst(t *testing.T) {
	sched, err := BuildLoanSchedule(baseInput(t, MethodEqualPrincipal))
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	if got := sched.Rows[0].BalanceAfter; got != 11500000 {
		t.Errorf("首期后剩余本金 = %d 分, 期望 11500000 (115,000 元)", got)
	}
}

// 笔记 14：先息后本每期 600，末期 120,600，总利息 14,400，全期 134,400。
func TestInterestFirstSchedule(t *testing.T) {
	sched, err := BuildLoanSchedule(baseInput(t, MethodInterestFirst))
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	if got := sched.Rows[0].TotalMinor; got != 60000 {
		t.Errorf("首期 = %d 分, 期望 60000 (600 元)", got)
	}
	if got := sched.Rows[0].PrincipalMinor; got != 0 {
		t.Errorf("首期本金 = %d, 期望 0", got)
	}
	if got := sched.Rows[23].TotalMinor; got != 12060000 {
		t.Errorf("末期 = %d 分, 期望 12060000 (120,600 元)", got)
	}
	if got := sched.TotalInterest; got != 1440000 {
		t.Errorf("总利息 = %d 分, 期望 1440000 (14,400 元)", got)
	}
	if got := sched.TotalPayment; got != 13440000 {
		t.Errorf("全期 = %d 分, 期望 13440000 (134,400 元)", got)
	}
}

// 笔记 14：等额本息首期 5,318.47，全期利息 7,643.39，末期无剩余本金。
func TestEqualPaymentSchedule(t *testing.T) {
	sched, err := BuildLoanSchedule(baseInput(t, MethodEqualPayment))
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	if got := sched.Rows[0].TotalMinor; got != 531847 {
		t.Errorf("首期月供 = %d 分, 期望 531847 (5,318.47 元)", got)
	}
	if got := sched.Rows[0].InterestMinor; got != 60000 {
		t.Errorf("首期利息 = %d 分, 期望 60000 (600 元)", got)
	}
	if got := sched.Rows[0].PrincipalMinor; got != 471847 {
		t.Errorf("首期本金 = %d 分, 期望 471847 (4,718.47 元)", got)
	}
	// 还完首期剩 115,281.53
	if got := sched.Rows[0].BalanceAfter; got != 11528153 {
		t.Errorf("首期后剩余 = %d 分, 期望 11528153 (115,281.53 元)", got)
	}
	if got := sched.TotalInterest; got != 764339 {
		t.Errorf("总利息 = %d 分, 期望 764339 (7,643.39 元)", got)
	}
	if sched.FinalBalance != 0 {
		t.Errorf("期末余额 = %d, 期望 0", sched.FinalBalance)
	}
	if sched.TotalPrincipal != 12000000 {
		t.Errorf("本金合计 = %d, 期望 12000000", sched.TotalPrincipal)
	}
}

// 笔记 14：零利率等额本息按本金均分，首期 5,000。
func TestZeroRateEqualPayment(t *testing.T) {
	in := baseInput(t, MethodEqualPayment)
	in.AnnualRate = mustRate(t, "0")
	sched, err := BuildLoanSchedule(in)
	if err != nil {
		t.Fatalf("BuildLoanSchedule 出错: %v", err)
	}
	if got := sched.Rows[0].TotalMinor; got != 500000 {
		t.Errorf("零利率首期 = %d 分, 期望 500000 (5,000 元)", got)
	}
	if sched.TotalInterest != 0 {
		t.Errorf("零利率总利息 = %d, 期望 0", sched.TotalInterest)
	}
	if sched.TotalPrincipal != 12000000 {
		t.Errorf("本金合计 = %d, 期望 12000000", sched.TotalPrincipal)
	}
}

// 笔记 12「样例五」：三种方式的逐期本金合计都应为 120,000。
func TestAllMethodsPrincipalSum(t *testing.T) {
	for _, m := range []string{MethodInterestFirst, MethodEqualPrincipal, MethodEqualPayment} {
		sched, err := BuildLoanSchedule(baseInput(t, m))
		if err != nil {
			t.Fatalf("%s 出错: %v", m, err)
		}
		if sched.TotalPrincipal != 12000000 {
			t.Errorf("%s 本金合计 = %d, 期望 12000000", m, sched.TotalPrincipal)
		}
		if sched.FinalBalance != 0 {
			t.Errorf("%s 期末余额 = %d, 期望 0", m, sched.FinalBalance)
		}
	}
}

// 短月规则：1 月 31 日按月推进遇 2 月取实际月末，次月恢复原锚点。
func TestAddMonthsShortMonth(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	base := time.Date(2027, 1, 31, 0, 0, 0, 0, loc)
	feb := addMonths(base, 1)
	if feb.Month() != time.February || feb.Day() != 28 {
		t.Errorf("1/31 + 1月 = %v, 期望 2027-02-28", feb.Format("2006-01-02"))
	}
	mar := addMonths(base, 2)
	if mar.Month() != time.March || mar.Day() != 31 {
		t.Errorf("1/31 + 2月 = %v, 期望 2027-03-31", mar.Format("2006-01-02"))
	}
	// 闰年
	leap := time.Date(2028, 1, 31, 0, 0, 0, 0, loc)
	febLeap := addMonths(leap, 1)
	if febLeap.Day() != 29 {
		t.Errorf("2028/1/31 + 1月 = %v, 期望 2028-02-29", febLeap.Format("2006-01-02"))
	}
}

func TestParseRate(t *testing.T) {
	cases := []struct {
		in    string
		valid bool
	}{
		{"0.06", true},
		{"0", true},
		{"0.0", true},
		{"1", true},
		{"0.125", true},
		{"", false},
		{"abc", false},
		{"1e-2", false},
		{"0.06.1", false},
	}
	for _, c := range cases {
		_, err := ParseRate(c.in)
		if (err == nil) != c.valid {
			t.Errorf("ParseRate(%q) valid=%v, 期望 %v (err=%v)", c.in, err == nil, c.valid, err)
		}
	}
}

func TestUnknownMethod(t *testing.T) {
	_, err := BuildLoanSchedule(baseInput(t, "bogus"))
	if err == nil {
		t.Fatal("未知还款方式应当报错")
	}
}
