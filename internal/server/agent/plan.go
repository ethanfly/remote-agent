package agent

import "context"

func (c *Coordinator) DraftPlan(ctx context.Context, model *ResolvedLLM, goal string) (string, error) {
	result, err := c.callLLM(ctx, model, []chatMsg{
		{Role: "system", Content: "把目标拆成 1 到 20 个顺序执行、自包含的中文步骤，保留用户限制。只返回 JSON 数组，每项含 Text 字符串和 Optional 布尔值。必要步骤不可选。禁止执行操作。"},
		{Role: "user", Content: goal},
	}, nil, func(string) {})
	if err != nil || len(result.ToolCalls) > 0 {
		return "", err
	}
	raw, _ := result.Content.(string)
	return raw, nil
}
