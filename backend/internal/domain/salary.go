package domain

import "time"

// SalarySheet 只保存用户确认的月度试算参数。金额为整数分；nil 表示没有勾选该项。
type SalarySheet struct {
	Mode            string      `json:"mode"`
	AllowanceMinor  int64       `json:"allowance_minor"`
	BaseMinor       *int64      `json:"base_minor,omitempty"`
	Commission      *Commission `json:"commission,omitempty"`
	AttendanceMinor *int64      `json:"attendance_minor,omitempty"`
	HourlyMinor     *int64      `json:"hourly_minor,omitempty"`
	Pieces          []PieceRate `json:"pieces,omitempty"`
	InsuranceMinor  *int64      `json:"insurance_minor,omitempty"`
	FundMinor       *int64      `json:"fund_minor,omitempty"`
	TaxMinor        int64       `json:"tax_minor"`
	LivingMinor     int64       `json:"living_minor"`
	Start           string      `json:"start"`
	End             string      `json:"end"`
	BreakMinutes    int         `json:"break_minutes"`
	WorkDays        int         `json:"work_days"`
	Hours100        int         `json:"hours_100"`
}

type Commission struct {
	// 无 rate_bps 时直接填提成金额，有时 amount_minor 表示业绩。
	AmountMinor int64  `json:"amount_minor"`
	RateBPS     *int64 `json:"rate_bps,omitempty"`
}

type PieceRate struct {
	Count     int64 `json:"count"`
	UnitMinor int64 `json:"unit_minor"`
}

type SalaryResult struct {
	Gross, Net, Restricted, WorkSeconds int64
}

const MaxPlanAmount int64 = 999_999_999_999

func validMoney(n int64) bool { return n >= 0 && n <= MaxPlanAmount }

// Calculate 的规则与前端预览一致：各计薪项四舍五入到分，个人公积金仅扣一次。
// 税和社保都是手填扣款，不根据城市或法定税率猜测。
func (s SalarySheet) Calculate(month time.Time) (SalaryResult, *AppError) {
	var result SalaryResult
	if !validMoney(s.LivingMinor) || !validMoney(s.TaxMinor) || !validMoney(s.AllowanceMinor) {
		return result, ErrValidation("请检查生活费和扣款金额")
	}
	for _, n := range []*int64{s.BaseMinor, s.HourlyMinor, s.AttendanceMinor, s.InsuranceMinor, s.FundMinor} {
		if n != nil && !validMoney(*n) {
			return result, ErrValidation("请检查计薪和扣款金额")
		}
	}
	if s.Mode == "allowance" {
		if s.AllowanceMinor == 0 || s.BaseMinor != nil || s.Commission != nil || s.AttendanceMinor != nil ||
			s.HourlyMinor != nil || len(s.Pieces) > 0 || s.InsuranceMinor != nil || s.FundMinor != nil ||
			s.TaxMinor != 0 || s.Start != "" || s.End != "" || s.BreakMinutes != 0 || s.Hours100 != 0 || s.WorkDays != 0 {
			return result, ErrValidation("生活费模式只需填写收到的生活费与预计开销")
		}
		result.Gross, result.Net = s.AllowanceMinor, s.AllowanceMinor
		return result, nil
	}
	if s.Mode != "salary" || s.AllowanceMinor != 0 {
		return result, ErrValidation("请选择工资或生活费模式")
	}

	start, e1 := time.Parse("15:04", s.Start)
	end, e2 := time.Parse("15:04", s.End)
	if e1 != nil || e2 != nil || len(s.Start) != 5 || len(s.End) != 5 || start.Equal(end) {
		return result, ErrValidation("请检查上下班时间")
	}
	span := (int(end.Sub(start).Minutes()) + 1440) % 1440
	days := month.AddDate(0, 1, -1).Day()
	if s.WorkDays < 1 || s.WorkDays > days || s.BreakMinutes < 0 || s.BreakMinutes >= span ||
		s.Hours100 < 0 || s.Hours100 > days*2400 {
		return result, ErrValidation("请核对出勤天数、休息时间和工时")
	}
	result.WorkSeconds = int64((span - s.BreakMinutes) * s.WorkDays * 60)
	if s.Hours100 != 0 {
		result.WorkSeconds = int64(s.Hours100) * 36
	}

	for _, part := range []*int64{s.BaseMinor, s.AttendanceMinor} {
		if part != nil {
			result.Gross += *part
		}
	}
	if s.HourlyMinor != nil {
		result.Gross += (*s.HourlyMinor*result.WorkSeconds + 1800) / 3600
	}
	if c := s.Commission; c != nil {
		if !validMoney(c.AmountMinor) {
			return result, ErrValidation("请检查提成金额")
		}
		value := c.AmountMinor
		if c.RateBPS != nil {
			if *c.RateBPS < 0 || *c.RateBPS > 10000 {
				return result, ErrValidation("提成比例须在 0 到 100% 之间")
			}
			value = (value**c.RateBPS + 5000) / 10000
		}
		result.Gross += value
	}
	if len(s.Pieces) > 12 {
		return result, ErrValidation("计件项目最多 12 项")
	}
	for _, row := range s.Pieces {
		if row.Count < 1 || row.Count > 10_000_000 || row.UnitMinor < 1 || row.UnitMinor > MaxPlanAmount/row.Count {
			return result, ErrValidation("请检查件数与单价")
		}
		result.Gross += row.Count * row.UnitMinor
	}
	if !validMoney(result.Gross) || result.Gross == 0 {
		return result, ErrValidation("应发工资须大于 0，整数部分最多 10 位")
	}
	result.Net = result.Gross - s.TaxMinor
	if s.InsuranceMinor != nil {
		result.Net -= *s.InsuranceMinor
	}
	if s.FundMinor != nil {
		result.Net -= *s.FundMinor
		result.Restricted = 2 * *s.FundMinor
	}
	if result.Net < 0 {
		return result, ErrValidation("扣款合计超过应发工资")
	}
	return result, nil
}
