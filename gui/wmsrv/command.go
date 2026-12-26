package wmsrv

import "strings"

// Command is what p9wm's win/N/cmd has, as JSON: the last command of the
// shell in window N.
type Command struct {
	Prompt bool   `json:"prompt"` // the shell waits for another; else this one runs
	Status int    `json:"status"` // its exit status, once it is done
	Cmd    string `json:"cmd"`    // "": none yet
	Output string `json:"output"`
	Cut    bool   `json:"cut,omitempty"` // it was more than the terminal keeps: the beginning is gone
}

// LastOutput is what cmd, the last command in a window with this text, wrote.
// kitty's own answer is out, but it knows only whole lines: if cmd wrote
// nothing, or its last line has no end, out is from an earlier command. The
// line where cmd was typed comes after it then, and what cmd wrote is from
// there to the prompt, which is as it was before cmd.
func LastOutput(text, cmd, out string, done bool) string {
	text = "\n" + strings.TrimRight(text, "\n")
	cmd = strings.TrimRight(cmd[strings.LastIndexByte(cmd, '\n')+1:], " ")
	if cmd == "" {
		return out
	}
	i := strings.LastIndex(text+"\n", cmd+"\n")
	last := text[:strings.LastIndexByte(text, '\n')+1] // without the prompt
	if i < 0 {
		switch {
		case out == "" && done && strings.Contains(cmd, "clear"):
			return strings.TrimPrefix(last, "\n")
		case out == "" || strings.HasSuffix(last, "\n"+out):
			return out // too long ago, but kitty knows
		case done && strings.Contains(cmd, "clear"):
			return strings.TrimPrefix(last, "\n")
		}
		return ""
	}
	if at := strings.LastIndex(text+"\n", "\n"+out); out != "" && at >= i {
		return out
	}
	prompt := text[strings.LastIndexByte(text[:i], '\n')+1 : i]
	rest := strings.TrimPrefix(text[i+len(cmd):], "\n")
	if done {
		var same bool
		rest, same = strings.CutSuffix(strings.TrimRight(rest, " "), strings.TrimRight(prompt, " "))
		if !same { // cd: the last line is a new prompt
			rest = rest[:strings.LastIndexByte(rest, '\n')+1]
		}
	}
	return rest
}
