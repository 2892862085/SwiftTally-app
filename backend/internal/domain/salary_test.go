package domain

import (
	"testing"
	"time"
)

func TestSalarySheet(t *testing.T) {
	month := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	amount := func(n int64) *int64 { return &n }
	s := SalarySheet{
		Mode: "salary", BaseMinor: amount(500000), AttendanceMinor: amount(30000), HourlyMinor: amount(2000),
		Commission: &Commission{AmountMinor: 1000000, RateBPS: amount(350)}, Pieces: []PieceRate{{Count: 150, UnitMinor: 250}, {Count: 10, UnitMinor: 50}},
		Start: "22:30", End: "07:00", BreakMinutes: 30, WorkDays: 22,
		InsuranceMinor: amount(50000), FundMinor: amount(60000), TaxMinor: 20000, LivingMinor: 250000,
	}
	r, e := s.Calculate(month)
	if e != nil || r != (SalaryResult{Gross: 955000, Net: 825000, Restricted: 120000, WorkSeconds: 633600}) {
		t.Fatalf("unexpected salary %+v: %v", r, e)
	}
	s.Hours100 = 450
	s.HourlyMinor = amount(201)
	s.Commission = &Commission{AmountMinor: 101, RateBPS: amount(5000)}
	if r, e := s.Calculate(month); e != nil || r.WorkSeconds != 16200 || r.Gross != 568956 {
		t.Fatalf("unexpected fractional cent rounding %+v: %v", r, e)
	}
	for key, change := range map[string]func(*SalarySheet){
		"zero shift": func(v *SalarySheet) { v.End = v.Start },
		"rest":       func(v *SalarySheet) { v.BreakMinutes = 510 },
		"days":       func(v *SalarySheet) { v.WorkDays = 29 },
		"rate":       func(v *SalarySheet) { v.Commission = &Commission{AmountMinor: 1, RateBPS: amount(10001)} },
		"overflow":   func(v *SalarySheet) { v.Pieces = []PieceRate{{Count: 10000000, UnitMinor: MaxPlanAmount}} },
		"overdeduct": func(v *SalarySheet) { v.InsuranceMinor = amount(1000000) },
		"negative":   func(v *SalarySheet) { v.FundMinor = amount(-1) },
		"bad mode":   func(v *SalarySheet) { v.Mode = "allowance" },
		"hours":      func(v *SalarySheet) { v.Hours100 = 67201 },
	} {
		bad := s
		change(&bad)
		if _, e := bad.Calculate(month); e == nil {
			t.Error("accepted invalid " + key)
		}
	}
	allowance := SalarySheet{Mode: "allowance", AllowanceMinor: 100000, LivingMinor: 200000}
	if r, e := allowance.Calculate(month); e != nil || r.Net != 100000 || r.WorkSeconds != 0 || r.Restricted != 0 {
		t.Fatalf("unexpected allowance %+v: %v", r, e)
	}
}
