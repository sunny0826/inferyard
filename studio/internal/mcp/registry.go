package mcp

func allTools() []Tool {
	var tools []Tool
	tools = append(tools, systemTools()...)
	tools = append(tools, assetTools()...)
	tools = append(tools, downloadTools()...)
	tools = append(tools, serviceTools()...)
	tools = append(tools, presetTools()...)
	tools = append(tools, benchmarkTools()...)
	tools = append(tools, sweepTools()...)
	tools = append(tools, reportTools()...)
	tools = append(tools, nodeTools()...)
	return tools
}
