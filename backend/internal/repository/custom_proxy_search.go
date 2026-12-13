package repository

import (
	"fmt"
	"strconv"
	"strings"
)

// proxyOptionSearchCondition 数字关键词同时匹配端口和 ID；文本搜索保持参数化。
func proxyOptionSearchCondition(search string, startArg int) (string, []any) {
	pattern := "%" + escapeLikePattern(search) + "%"
	args := []any{pattern}
	parts := []string{
		fmt.Sprintf(`LOWER(name) LIKE LOWER($%d) ESCAPE '\'`, startArg),
		fmt.Sprintf(`LOWER(host) LIKE LOWER($%d) ESCAPE '\'`, startArg),
	}
	if n, err := strconv.ParseInt(search, 10, 64); err == nil && n > 0 {
		if n <= 65535 {
			args = append(args, int(n))
			parts = append(parts, fmt.Sprintf(`port = $%d`, startArg+len(args)-1))
		}
		args = append(args, n)
		parts = append(parts, fmt.Sprintf(`id = $%d`, startArg+len(args)-1))
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}
