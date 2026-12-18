package gols

import (
	"context"
	"encoding/json"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type Signature struct {
	Label, Parameter string
}

func (c *Client) SignatureHelp(ctx context.Context, path string, at workspace.Position) (Signature, error) {
	var result struct {
		Signatures []struct {
			Label           string
			ActiveParameter *int
			Parameters      []struct{ Label json.RawMessage }
		}
		ActiveSignature, ActiveParameter int
	}
	err := c.conn.Call(ctx, "textDocument/signatureHelp", object{
		"textDocument": object{"uri": c.URI(path)}, "position": lspPosition(at),
	}, &result)
	if err != nil || len(result.Signatures) == 0 {
		return Signature{}, err
	}
	active := result.Signatures[min(len(result.Signatures)-1, max(0, result.ActiveSignature))]
	parameter := result.ActiveParameter
	if active.ActiveParameter != nil {
		parameter = *active.ActiveParameter
	}
	info := Signature{Label: active.Label}
	if parameter >= 0 && parameter < len(active.Parameters) {
		data := active.Parameters[parameter].Label
		if err := json.Unmarshal(data, &info.Parameter); err != nil {
			var offsets [2]int
			if err := json.Unmarshal(data, &offsets); err == nil && offsets[0] >= 0 && offsets[1] > offsets[0] {
				index := workspace.IndexText(info.Label)
				info.Parameter = info.Label[index.Offset(workspace.Position{Column: offsets[0]}):index.Offset(workspace.Position{Column: offsets[1]})]
			}
		}
	}
	return info, nil
}
