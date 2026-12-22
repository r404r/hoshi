package main

import "github.com/iamcheyan/hoshi/internal/chat"

func requestHasTool(req chat.Request, name string) bool {
	for _, tool := range req.Tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}
