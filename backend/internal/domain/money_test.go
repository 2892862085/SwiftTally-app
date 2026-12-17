package domain

import (
	"testing"
)

func TestParseYuanToMinor(t *testing.T) {
	cases := []struct {
		in    string
		want  int64
		isErr bool
	}{
		{"26", 2600, false},
		{"26.00", 2600, false},
		{"26.5", 2650, false},
		{"26.05", 2605, false},
		{"0.01", 1, false},
		{"8200", 820000, false},
		{"328.60", 32860, false},
		{"1,234.56", 123456, false},
		{"¥100", 10000, false},
		{"-26.00", -2600, false},
		{"0", 0, false},
		// 三位小数不得静默截断（验收 T01）
		{"1.005", 0, true},
		{"0.001", 0, true},
		{"", 0, true},
		{"abc", 0, true},
		{"1.2.3", 0, true},
		{"1e3", 0, true},
	}
	for _, c := range cases {
		got, err := ParseYuanToMinor(c.in)
		if c.isErr {
			if err == nil {
				t.Errorf("ParseYuanToMinor(%q) = %d, 期望报错", c.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseYuanToMinor(%q) 出错: %v", c.in, err)
			continue
		}
		if got != c.want {
			t.Errorf("ParseYuanToMinor(%q) = %d, 期望 %d", c.in, got, c.want)
		}
	}
}

func TestMinorToYuanString(t *testing.T) {
	cases := []struct {
		in   int64
		want string
	}{
		{2600, "26.00"},
		{1, "0.01"},
		{0, "0.00"},
		{-2600, "-26.00"},
		{123456, "1234.56"},
	}
	for _, c := range cases {
		if got := MinorToYuanString(c.in); got != c.want {
			t.Errorf("MinorToYuanString(%d) = %q, 期望 %q", c.in, got, c.want)
		}
	}
}

// 验收 T01：0、负数、三位小数、空金额都必须被拒绝。
func TestValidatePositiveAmount(t *testing.T) {
	if err := ValidatePositiveAmount(0); err == nil {
		t.Error("金额 0 应当被拒绝")
	}
	if err := ValidatePositiveAmount(-100); err == nil {
		t.Error("负金额应当被拒绝")
	}
	if err := ValidatePositiveAmount(1); err != nil {
		t.Errorf("金额 1 分应当通过: %v", err)
	}
	if err := ValidatePositiveAmount(MaxSafeMinor + 1); err == nil {
		t.Error("超出安全范围应当被拒绝")
	}
}

// 验收 T06：100.01 元两人均分，付款人为 A，A 担 50.01、B 担 50.00。
func TestSplitEqualOddCent(t *testing.T) {
	total := int64(10001) // 100.01 元
	// 成员次序 [A, B]，A 为付款人（索引 0）
	got := SplitEqual(total, []int64{1, 1}, 0)
	if len(got) != 2 {
		t.Fatalf("份额数 = %d, 期望 2", len(got))
	}
	if got[0] != 5001 {
		t.Errorf("A 应担 = %d 分, 期望 5001 (50.01 元)", got[0])
	}
	if got[1] != 5000 {
		t.Errorf("B 应担 = %d 分, 期望 5000 (50.00 元)", got[1])
	}
	if got[0]+got[1] != total {
		t.Errorf("合计 = %d, 期望 %d", got[0]+got[1], total)
	}
}

// 平局时优先付款人：成员次序 [A, B]，但 B 付款。
func TestSplitEqualTiePrefersPayer(t *testing.T) {
	total := int64(10001)
	// 付款人是索引 1（B），余量相同应优先 B
	got := SplitEqual(total, []int64{1, 1}, 1)
	if got[1] != 5001 {
		t.Errorf("付款人 B 应担 = %d, 期望 5001", got[1])
	}
	if got[0] != 5000 {
		t.Errorf("A 应担 = %d, 期望 5000", got[0])
	}
}

// 笔记 12 样例二：晚饭 128 元均分，各 64。
func TestSplitEqualEven(t *testing.T) {
	got := SplitEqual(12800, []int64{1, 1}, 0)
	if got[0] != 6400 || got[1] != 6400 {
		t.Errorf("128 元均分 = %v, 期望 [6400, 6400]", got)
	}
}

// 比例分摊 60/40。
func TestSplitEqualRatio(t *testing.T) {
	got := SplitEqual(10000, []int64{60, 40}, 0)
	if got[0] != 6000 || got[1] != 4000 {
		t.Errorf("60/40 分摊 = %v, 期望 [6000, 4000]", got)
	}
	if got[0]+got[1] != 10000 {
		t.Errorf("合计 = %d, 期望 10000", got[0]+got[1])
	}
}

// 退款冲回：负总额分摊，合计仍等于总额。
func TestSplitEqualNegative(t *testing.T) {
	got := SplitEqual(-2000, []int64{1, 1}, 0)
	if got[0]+got[1] != -2000 {
		t.Errorf("负总额合计 = %d, 期望 -2000", got[0]+got[1])
	}
}

// 任意总额下合计恒等于总额。
func TestSplitEqualAlwaysSums(t *testing.T) {
	for _, total := range []int64{1, 2, 3, 99, 100, 101, 10001, 12800, 999999} {
		got := SplitEqual(total, []int64{1, 1}, 0)
		if got[0]+got[1] != total {
			t.Errorf("总额 %d 分摊合计 = %d, 应相等", total, got[0]+got[1])
		}
	}
}

// 笔记 06：若 6 次存入只需分配 1,000 元，使用分计算前四次各 166.67，后两次各 166.66。
func TestSplitSixWayThousand(t *testing.T) {
	// 1,000 元 = 100000 分，分给 6 次
	got := SplitEqual(100000, []int64{1, 1, 1, 1, 1, 1}, 0)
	if len(got) != 6 {
		t.Fatalf("份数 = %d, 期望 6", len(got))
	}
	// 前四次 16667，后两次 16666
	for i := 0; i < 4; i++ {
		if got[i] != 16667 {
			t.Errorf("第%d 次 = %d, 期望 16667 (166.67 元)", i+1, got[i])
		}
	}
	for i := 4; i < 6; i++ {
		if got[i] != 16666 {
			t.Errorf("第%d 次 = %d, 期望 16666 (166.66 元)", i+1, got[i])
		}
	}
	var sum int64
	for _, v := range got {
		sum += v
	}
	if sum != 100000 {
		t.Errorf("合计 = %d, 期望 100000", sum)
	}
}

func TestRoundHalfUpDiv(t *testing.T) {
	cases := []struct{ a, b, want int64 }{
		{10, 3, 3},   // 3.33 → 3
		{11, 3, 4},   // 3.67 → 4
		{5, 2, 3},    // 2.5 → 3
		{4, 2, 2},
		{0, 5, 0},
		{-5, 2, -3},  // -2.5 → -3
	}
	for _, c := range cases {
		if got := RoundHalfUpDiv(c.a, c.b); got != c.want {
			t.Errorf("RoundHalfUpDiv(%d,%d) = %d, 期望 %d", c.a, c.b, got, c.want)
		}
	}
}

func TestCeilDiv(t *testing.T) {
	cases := []struct{ a, b, want int64 }{
		{10, 3, 4},
		{9, 3, 3},
		{1, 3, 1},
		{0, 3, 0},
		{420000, 6, 70000}, // 4,200 元 ÷ 6 次 = 700 元
	}
	for _, c := range cases {
		if got := CeilDiv(c.a, c.b); got != c.want {
			t.Errorf("CeilDiv(%d,%d) = %d, 期望 %d", c.a, c.b, got, c.want)
		}
	}
}
