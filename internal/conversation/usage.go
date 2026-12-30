package conversation

import (
	"github.com/AlonaBot/AlonaBot/contracts/execution"
	"github.com/AlonaBot/AlonaBot/sdk"
	"github.com/AlonaBot/AlonaBot/sdk/rpc"
	"github.com/AlonaBot/alonabot-agent/internal/config"
)

// Usage 按配置时区查询自然日用量，Core 从命令父调用取得用户与实例身份。
func Usage(c *sdk.CommandContext, period string) (execution.UsageResponse, int, error) {
	days, start, end, err := config.UsagePeriod(period, c.Config().String(config.TimezoneKey))
	if err != nil || days == 0 {
		return execution.UsageResponse{}, days, err
	}
	response, err := rpc.JSON[execution.UsageRequest, execution.UsageResponse](execution.UsageService).Call(c, execution.UsageRequest{
		FromMS: start.UnixMilli(), ToMS: end.UnixMilli(),
	})
	return response, days, err
}
