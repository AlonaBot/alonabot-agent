package config

import "time"

// 用量命令以配置时区的自然日统计，所有区间均含今天。
const (
	usageToday          = "today"
	usageLastSevenDays  = "7d"
	usageLastThirtyDays = "30d"
	oneDay              = 1
	sevenDays           = 7
	thirtyDays          = 30
)

// UsagePeriod 返回统计天数和左闭右开的自然日范围。未知参数返回零天，先于时区解析拒绝。
func UsagePeriod(period, timezone string) (days int, start, end time.Time, err error) {
	switch period {
	case usageToday:
		days = oneDay
	case usageLastSevenDays:
		days = sevenDays
	case usageLastThirtyDays:
		days = thirtyDays
	default:
		return 0, time.Time{}, time.Time{}, nil
	}
	location, err := PromptTimezone(timezone)
	if err != nil {
		return 0, time.Time{}, time.Time{}, err
	}
	year, month, day := time.Now().In(location).Date()
	return days, dayStart(year, month, day+1-days, location), dayStart(year, month, day+1, location), nil
}

// dayStart 先按日历归一化跨月日期，再定位当地首个有效时刻；午夜跳过时取时区切换点。
func dayStart(year int, month time.Month, day int, loc *time.Location) time.Time {
	year, month, day = time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, loc)
	if start.Day() != day {
		_, next := start.ZoneBounds()
		return next
	}
	// 午夜回拨时，Date 可能选中第二个零点。
	prev := start.Add(-time.Nanosecond)
	if prev.Day() == day {
		_, before := prev.Zone()
		_, after := start.Zone()
		return start.Add(time.Duration(after-before) * time.Second)
	}
	return start
}
