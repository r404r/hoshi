package chat

import (
	"encoding/json"
	"math"
	"math/bits"

	"github.com/iamcheyan/hoshi/internal/pimsg"
	"golang.org/x/text/width"
)

// EstimateInput approximates input tokens without a provider tokenizer.
func EstimateInput(req Request) int {
	total := uint64(11) + textTokens(req.Text)
	if req.System != "" {
		total += 8 + textTokens(req.System)
	}
	for _, img := range req.Images {
		if req.BlockImages || req.ImageUnsupported {
			break
		}
		if img.Width <= 0 || img.Height <= 0 {
			continue
		}
		hi, lo := bits.Mul64(uint64(img.Width), uint64(img.Height))
		if hi >= 750 {
			return math.MaxInt
		}
		cost, rest := bits.Div64(hi, lo, 750)
		if cost >= math.MaxInt-total {
			return math.MaxInt
		}
		total += cost
		if rest != 0 {
			total++
		}
	}
	for _, tool := range req.Tools {
		schema, _ := json.Marshal(tool.Parameters)
		total += 8 + textTokens(tool.Name) + textTokens(tool.Description) + textTokens(string(schema))
	}
	if system := pimsg.CurrentSystemMessage(req.Context); system != nil {
		total += textTokens(system.SystemPrompt())
	}
	for _, message := range req.Context {
		if message.Role == pimsg.RoleSystem {
			continue // Already folded above.
		}
		size := uint64(EstimateMessageTokens(message, req.BlockImages || req.ImageUnsupported))
		if size >= math.MaxInt-total {
			return math.MaxInt
		}
		total += size
	}
	for _, turn := range req.History {
		cost := 16 + textTokens(turn.User) + textTokens(turn.Assistant)
		if cost >= math.MaxInt-total {
			return math.MaxInt
		}
		total += cost
	}
	return int(total)
}

// EstimateMessageTokens uses the same text and attachment costs for pending
// requests, projected usage since the last response, and retained history.
func EstimateMessageTokens(message pimsg.Message, skipImages bool) int {
	switch message.Role {
	case pimsg.RoleAssistant:
		if message.StopReason == pimsg.StopError || message.StopReason == pimsg.StopAborted {
			return 0
		}
	case pimsg.RoleBashExecution:
		if message.ExcludeFromContext != nil && *message.ExcludeFromContext {
			return 0
		}
	case pimsg.RoleSystem:
		size := textTokens(message.SystemPrompt())
		for _, tool := range message.ToolsAdded {
			size += 8 + textTokens(tool.Name) + textTokens(tool.Description) + textTokens(string(tool.Parameters))
		}
		return int(size)
	}
	size := uint64(8) + textTokens(message.Summary) + textTokens(message.Command) + textTokens(message.Output)
	for _, block := range message.ContentBlocks() {
		size += textTokens(block.Text) + textTokens(block.Thinking) + textTokens(block.Name) + textTokens(string(block.Arguments))
		if block.Type == pimsg.BlockImage && !skipImages {
			size += 1200 // Pi history does not carry image dimensions.
		}
	}
	return int(size)
}

// EstimateTextTokens approximates the token count for a text fragment without
// contacting the provider tokenizer. It is used for partial responses when a
// streaming provider has not emitted its final usage record yet.
func EstimateTextTokens(text string) int {
	return int(textTokens(text))
}

func textTokens(text string) uint64 {
	var ascii, tokens uint64
	for _, r := range text {
		if r < 128 {
			ascii++
			continue
		}
		tokens++
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			tokens++
		}
	}
	return tokens + (ascii+2)/3
}
