package domain

import (
	"errors"
	"time"
)

// 到期日计算方式。
const (
	DueModeFixedDay   = "fixed_day"   // 出账月 + month_offset 的 due_day 日
	DueModeDaysAfter  = "days_after"  // 出账日之后若干自然日
	DueModeMonthEnd   = "month_end"   // 出账月月末
	DueModeManual     = "manual"      // 手工还款表
)

var (
	// ErrBillCycleInvalid 表示账单周期配置无法产生合法账期。
	ErrBillCycleInvalid = errors.New("invalid billing cycle")
)

// BillingRule 是借贷账户的出账与到期规则（笔记 13 第二节）。
//
// 账单日决定哪些记录进入本期；还款日决定何时准备现金、归入哪张月账单。
// 两个字段即使同为 8 号也分别存储。
type BillingRule struct {
	CloseDay        int    // 出账锚点日 1-31，月末用 31 表示
	Inclusive       bool   // 出账日当天是否计入本期（含当日为 true）
	DueMode         string // 到期计算方式
	MonthOffset     int    // 到期相对出账月的月份偏移，fixed_day 用
	DueDay          int    // 到期日 1-31，fixed_day 用
	DaysAfterClose  int    // 出账后自然日数，days_after 用
	ValidFrom       time.Time
	RemindBeforeClose int  // 出账前提醒天数
	MonthEndLead    int    // 月末汇总提前天数
	RemindBeforeDue []int  // 到期前提醒天数列表
	NotifyAt        string // 提醒时间 "HH:MM"
}

// Period 是一个账期。
type Period struct {
	Start         time.Time // 本期入账起点（含）
	EndExclusive  time.Time // 本期入账终点（不含）
	CloseDate     time.Time // 出账日
	DueDate       time.Time // 到期日
	ReminderDates []time.Time
}

// dayOrMonthEnd 把锚点日落到指定月份，短月取实际最后一日。
func dayOrMonthEnd(year int, month time.Month, day int, loc *time.Location) time.Time {
	last := daysInMonth(year, month)
	if day > last {
		day = last
	}
	if day < 1 {
		day = 1
	}
	return time.Date(year, month, day, 0, 0, 0, 0, loc)
}

// CloseDateFor 返回给定出账月份（YYYY-MM）的实际出账日。
func (r BillingRule) CloseDateFor(year int, month time.Month, loc *time.Location) time.Time {
	return dayOrMonthEnd(year, month, r.CloseDay, loc)
}

// PeriodFor 生成指定出账月的账期。
//
// 归集规则（笔记 13「按上个截账日之后到本次截账日当天结束」）：
//   - Inclusive=true：起点为上个出账日次日，终点为本次出账日次日（当天算本期）；
//   - Inclusive=false：起点为上个出账日当天，终点为本次出账日当天（当天算下期）。
//
// 到期规则：
//   - fixed_day：出账月 + MonthOffset 的 DueDay 日，短月取月末；
//   - days_after：出账日 + DaysAfterClose 自然日；
//   - month_end：出账月 + MonthOffset 的月末。
func (r BillingRule) PeriodFor(year int, month time.Month, loc *time.Location) (Period, error) {
	if r.CloseDay < 1 || r.CloseDay > 31 {
		return Period{}, ErrBillCycleInvalid
	}
	closeDate := r.CloseDateFor(year, month, loc)

	prevYear, prevMonth := year, month-1
	if prevMonth < time.January {
		prevYear, prevMonth = prevYear-1, time.December
	}
	prevClose := r.CloseDateFor(prevYear, prevMonth, loc)

	var start, endExclusive time.Time
	if r.Inclusive {
		// 含当日：上个截账日之后到本次截账日当天结束
		start = prevClose.AddDate(0, 0, 1)
		endExclusive = closeDate.AddDate(0, 0, 1)
	} else {
		// 账单日当天算下期：含上次日、不含本次日
		start = prevClose
		endExclusive = closeDate
	}

	due, err := r.dueDateFor(year, month, closeDate, loc)
	if err != nil {
		return Period{}, err
	}
	if due.Before(closeDate) {
		// 到期日早于出账日的配置需修正
		return Period{}, ErrBillCycleInvalid
	}

	p := Period{
		Start:        start,
		EndExclusive: endExclusive,
		CloseDate:    closeDate,
		DueDate:      due,
	}
	p.ReminderDates = r.remindersFor(closeDate, due, loc)
	return p, nil
}

func (r BillingRule) dueDateFor(year int, month time.Month, closeDate time.Time, loc *time.Location) (time.Time, error) {
	switch r.DueMode {
	case DueModeFixedDay:
		if r.DueDay < 1 || r.DueDay > 31 {
			return time.Time{}, ErrBillCycleInvalid
		}
		targetYear, targetMonth := year, time.Month(int(month)+r.MonthOffset)
		for targetMonth > time.December {
			targetYear++
			targetMonth -= 12
		}
		for targetMonth < time.January {
			targetYear--
			targetMonth += 12
		}
		return dayOrMonthEnd(targetYear, targetMonth, r.DueDay, loc), nil

	case DueModeDaysAfter:
		if r.DaysAfterClose <= 0 {
			return time.Time{}, ErrBillCycleInvalid
		}
		return closeDate.AddDate(0, 0, r.DaysAfterClose), nil

	case DueModeMonthEnd:
		targetYear, targetMonth := year, time.Month(int(month)+r.MonthOffset)
		for targetMonth > time.December {
			targetYear++
			targetMonth -= 12
		}
		for targetMonth < time.January {
			targetYear--
			targetMonth += 12
		}
		return dayOrMonthEnd(targetYear, targetMonth, 31, loc), nil

	case DueModeManual:
		// 手工还款表不产生推算到期日，由调用方提供
		return closeDate, nil

	default:
		return time.Time{}, ErrBillCycleInvalid
	}
}

// remindersFor 生成提醒日期（笔记 13 第二节与 API 示例）。
//
//   - 出账前提醒：closeDate - RemindBeforeClose；
//   - 月末汇总：到期日所在月的前一个月月末 - MonthEndLead；
//   - 到期前提醒：dueDate - 各 RemindBeforeDue。
//
// 相同日期去重并按时间升序。
func (r BillingRule) remindersFor(closeDate, dueDate time.Time, loc *time.Location) []time.Time {
	set := map[string]time.Time{}
	add := func(d time.Time) {
		set[d.Format("2006-01-02")] = d
	}
	if r.RemindBeforeClose > 0 {
		add(closeDate.AddDate(0, 0, -r.RemindBeforeClose))
	}
	if r.MonthEndLead > 0 {
		// 到期月上月的月末
		prevYear, prevMonth := dueDate.Year(), dueDate.Month()-1
		if prevMonth < time.January {
			prevYear, prevMonth = prevYear-1, time.December
		}
		monthEnd := dayOrMonthEnd(prevYear, prevMonth, 31, loc)
		add(monthEnd.AddDate(0, 0, -r.MonthEndLead))
	}
	for _, lead := range r.RemindBeforeDue {
		if lead > 0 {
			add(dueDate.AddDate(0, 0, -lead))
		}
	}
	out := make([]time.Time, 0, len(set))
	for _, d := range set {
		out = append(out, d)
	}
	// 升序排序
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].Before(out[j-1]); j-- {
			out[j-1], out[j] = out[j], out[j-1]
		}
	}
	return out
}

// NextPeriods 从参考日期起生成连续 count 个账期。
func (r BillingRule) NextPeriods(from time.Time, count int, loc *time.Location) ([]Period, error) {
	if count <= 0 {
		return nil, nil
	}
	year, month := from.Year(), from.Month()
	// 若参考日期已过本月出账日，从下个出账月开始
	closeThis := r.CloseDateFor(year, month, loc)
	if from.After(closeThis) {
		month++
		if month > time.December {
			year, month = year+1, time.January
		}
	}
	out := make([]Period, 0, count)
	for i := 0; i < count; i++ {
		y, m := year, time.Month(int(month)+i)
		for m > time.December {
			y++
			m -= 12
		}
		p, err := r.PeriodFor(y, m, loc)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// PeriodContaining 返回某笔入账日期所属的账期。
func (r BillingRule) PeriodContaining(occurredAt time.Time, loc *time.Location) (Period, error) {
	local := occurredAt.In(loc)
	// 逐月探测：入账日所属出账日可能是当月或次月
	for _, delta := range []int{0, 1, -1} {
		y, m := local.Year(), time.Month(int(local.Month())+delta)
		for m > time.December {
			y++
			m -= 12
		}
		for m < time.January {
			y--
			m += 12
		}
		p, err := r.PeriodFor(y, m, loc)
		if err != nil {
			return Period{}, err
		}
		if !local.Before(p.Start) && local.Before(p.EndExclusive) {
			return p, nil
		}
	}
	return Period{}, ErrBillCycleInvalid
}
