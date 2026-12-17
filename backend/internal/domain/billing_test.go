package domain

import (
	"testing"
	"time"
)

// API 文档「每月 8 日出账，次月 8 日还款」示例：
//
//	periods[0] start=2026-12-09 end_exclusive=2027-01-09 close=2027-01-08 due=2027-02-08
//	          reminders=[2027-01-07, 2027-01-30, 2027-02-07]
//	periods[1] start=2027-01-09 end_exclusive=2027-02-09 close=2027-02-08 due=2027-03-08
//	          reminders=[2027-02-07, 2027-02-27, 2027-03-07]
//	periods[2] start=2027-02-09 end_exclusive=2027-03-09 close=2027-03-08 due=2027-04-08
//	          reminders=[2027-03-07, 2027-03-30, 2027-04-07]
func exampleRule() BillingRule {
	loc := time.FixedZone("CST", 8*3600)
	return BillingRule{
		CloseDay:          8,
		Inclusive:         true,
		DueMode:           DueModeFixedDay,
		MonthOffset:       1,
		DueDay:            8,
		ValidFrom:         time.Date(2027, 1, 1, 0, 0, 0, 0, loc),
		RemindBeforeClose: 1,
		MonthEndLead:      1,
		RemindBeforeDue:   []int{1},
		NotifyAt:          "09:00",
	}
}

func fmtDates(ds []time.Time) []string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.Format("2006-01-02")
	}
	return out
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestBillingRuleThreePeriods(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	periods, err := r.NextPeriods(time.Date(2026, 12, 17, 0, 0, 0, 0, loc), 3, loc)
	if err != nil {
		t.Fatalf("NextPeriods 出错: %v", err)
	}
	if len(periods) != 3 {
		t.Fatalf("期数 = %d, 期望 3", len(periods))
	}

	want := []struct {
		start, endExcl, close, due string
		reminders                  []string
	}{
		{"2026-12-09", "2027-01-09", "2027-01-08", "2027-02-08",
			[]string{"2027-01-07", "2027-01-30", "2027-02-07"}},
		{"2027-01-09", "2027-02-09", "2027-02-08", "2027-03-08",
			[]string{"2027-02-07", "2027-02-27", "2027-03-07"}},
		{"2027-02-09", "2027-03-09", "2027-03-08", "2027-04-08",
			[]string{"2027-03-07", "2027-03-30", "2027-04-07"}},
	}

	for i, w := range want {
		p := periods[i]
		if got := p.Start.Format("2006-01-02"); got != w.start {
			t.Errorf("期%d start = %s, 期望 %s", i+1, got, w.start)
		}
		if got := p.EndExclusive.Format("2006-01-02"); got != w.endExcl {
			t.Errorf("期%d end_exclusive = %s, 期望 %s", i+1, got, w.endExcl)
		}
		if got := p.CloseDate.Format("2006-01-02"); got != w.close {
			t.Errorf("期%d close_date = %s, 期望 %s", i+1, got, w.close)
		}
		if got := p.DueDate.Format("2006-01-02"); got != w.due {
			t.Errorf("期%d due_date = %s, 期望 %s", i+1, got, w.due)
		}
		if got := fmtDates(p.ReminderDates); !eqStrings(got, w.reminders) {
			t.Errorf("期%d reminders = %v, 期望 %v", i+1, got, w.reminders)
		}
	}
}

// 笔记 13 第二节表格：入账日归属哪个出账日、哪天到期。
func TestPeriodContaining(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	cases := []struct {
		occurred string
		close    string
		due      string
	}{
		{"2027-01-01", "2027-01-08", "2027-02-08"},
		{"2027-01-08", "2027-01-08", "2027-02-08"}, // 含当日
		{"2027-01-09", "2027-02-08", "2027-03-08"},
		{"2027-12-01", "2027-12-08", "2028-01-08"},
	}
	for _, c := range cases {
		occ, err := time.ParseInLocation("2006-01-02", c.occurred, loc)
		if err != nil {
			t.Fatalf("解析 %s: %v", c.occurred, err)
		}
		p, err := r.PeriodContaining(occ, loc)
		if err != nil {
			t.Fatalf("PeriodContaining(%s) 出错: %v", c.occurred, err)
		}
		if got := p.CloseDate.Format("2006-01-02"); got != c.close {
			t.Errorf("入账 %s 归属出账日 = %s, 期望 %s", c.occurred, got, c.close)
		}
		if got := p.DueDate.Format("2006-01-02"); got != c.due {
			t.Errorf("入账 %s 应还日 = %s, 期望 %s", c.occurred, got, c.due)
		}
	}
}

// 验收 T26：8 日含当天截账，8 日和 9 日各一笔，分别在当月和次月 8 日出账。
func TestInclusiveCloseDay(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	d8, _ := time.ParseInLocation("2006-01-02", "2027-01-08", loc)
	d9, _ := time.ParseInLocation("2006-01-02", "2027-01-09", loc)

	p8, err := r.PeriodContaining(d8, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	p9, err := r.PeriodContaining(d9, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	if got := p8.CloseDate.Format("2006-01-02"); got != "2027-01-08" {
		t.Errorf("1/8 归属出账日 = %s, 期望 2027-01-08", got)
	}
	if got := p9.CloseDate.Format("2006-01-02"); got != "2027-02-08" {
		t.Errorf("1/9 归属出账日 = %s, 期望 2027-02-08", got)
	}
	// 各自再顺延至下一月还款
	if got := p8.DueDate.Format("2006-01-02"); got != "2027-02-08" {
		t.Errorf("1/8 应还日 = %s, 期望 2027-02-08", got)
	}
	if got := p9.DueDate.Format("2006-01-02"); got != "2027-03-08" {
		t.Errorf("1/9 应还日 = %s, 期望 2027-03-08", got)
	}
}

// 笔记 13：指定 29-31 日遇短月取实际月末，次月恢复原日。
func TestShortMonthCloseDay(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := BillingRule{
		CloseDay: 31, Inclusive: true,
		DueMode: DueModeFixedDay, MonthOffset: 1, DueDay: 31,
	}
	// 2027 年 2 月出账日应为 2/28
	feb, err := r.PeriodFor(2027, time.February, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	if got := feb.CloseDate.Format("2006-01-02"); got != "2027-02-28" {
		t.Errorf("2027-02 出账日 = %s, 期望 2027-02-28", got)
	}
	// 3 月恢复 31 日
	mar, err := r.PeriodFor(2027, time.March, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	if got := mar.CloseDate.Format("2006-01-02"); got != "2027-03-31" {
		t.Errorf("2027-03 出账日 = %s, 期望 2027-03-31", got)
	}
	// 闰年 2 月
	leap, err := r.PeriodFor(2028, time.February, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	if got := leap.CloseDate.Format("2006-01-02"); got != "2028-02-29" {
		t.Errorf("2028-02 出账日 = %s, 期望 2028-02-29", got)
	}
}

// 验收 T25：1 月 1 日借款，8 日出账，次月 8 日到期；
// 1 月 30 日和 2 月 7 日提醒，1 月不算本期应还。
func TestBorrowJanuaryDueFebruary(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	occ, _ := time.ParseInLocation("2006-01-02", "2027-01-01", loc)
	p, err := r.PeriodContaining(occ, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	// 出账日 1/8，到期日 2/8：1 月到期负债不含这笔
	if got := p.DueDate.Format("2006-01-02"); got != "2027-02-08" {
		t.Errorf("应还日 = %s, 期望 2027-02-08", got)
	}
	// 提醒含 1/30（月末汇总）与 2/7（到期前 1 天）
	rem := fmtDates(p.ReminderDates)
	wantRem := []string{"2027-01-07", "2027-01-30", "2027-02-07"}
	if !eqStrings(rem, wantRem) {
		t.Errorf("提醒 = %v, 期望 %v", rem, wantRem)
	}
}

// 到期日早于出账日的配置必须被拒绝（笔记 13「到期日早于出账日的配置需修正」）。
func TestDueBeforeCloseRejected(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := BillingRule{
		CloseDay: 8, Inclusive: true,
		DueMode: DueModeFixedDay, MonthOffset: 0, DueDay: 1, // 同月 1 日 < 出账 8 日
	}
	if _, err := r.PeriodFor(2027, time.January, loc); err == nil {
		t.Fatal("到期日早于出账日应当报错")
	}
}

// 不含当日：8 日当天算下期。
func TestExclusiveCloseDay(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	r.Inclusive = false
	d8, _ := time.ParseInLocation("2006-01-02", "2027-01-08", loc)
	p, err := r.PeriodContaining(d8, loc)
	if err != nil {
		t.Fatalf("出错: %v", err)
	}
	// 1/8 当天算下期 → 归属 2/8 出账
	if got := p.CloseDate.Format("2006-01-02"); got != "2027-02-08" {
		t.Errorf("不含当日时 1/8 归属出账日 = %s, 期望 2027-02-08", got)
	}
}

func TestUnknownDueMode(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	r := exampleRule()
	r.DueMode = "bogus"
	if _, err := r.PeriodFor(2027, time.January, loc); err == nil {
		t.Fatal("未知到期方式应当报错")
	}
}
