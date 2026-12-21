package lark

import "strings"

// CommandKind identifies a chat command understood by the bot.
type CommandKind string

// Supported chat commands.
const (
	CommandNone     CommandKind = ""
	CommandHelp     CommandKind = "help"
	CommandNew      CommandKind = "new"
	CommandAgents   CommandKind = "agents"
	CommandAgent    CommandKind = "agent"
	CommandSessions CommandKind = "sessions"
	CommandSession  CommandKind = "session"
	CommandCancel   CommandKind = "cancel"
	CommandWhoAmI   CommandKind = "whoami"
	CommandUnknown  CommandKind = "unknown"
)

// Command is one parsed /command.
type Command struct {
	Kind CommandKind
	Arg  string
	Raw  string
}

// ParseCommand parses a leading slash command. Anything that does not start
// with "/" is normal prompt text.
func ParseCommand(text string) Command {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return Command{}
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return Command{}
	}
	head := strings.ToLower(strings.TrimPrefix(fields[0], "/"))
	// Tolerate "/cancel@bot" style suffixes written by some clients.
	if i := strings.IndexByte(head, '@'); i > 0 {
		head = head[:i]
	}
	if head == "" {
		return Command{}
	}
	arg := strings.TrimSpace(strings.Join(fields[1:], " "))
	switch head {
	case "help", "start", "?":
		return Command{Kind: CommandHelp, Raw: trimmed}
	case "new", "reset", "clear":
		return Command{Kind: CommandNew, Raw: trimmed}
	case "agents", "list":
		return Command{Kind: CommandAgents, Raw: trimmed}
	case "agent", "switch", "use":
		return Command{Kind: CommandAgent, Arg: arg, Raw: trimmed}
	case "sessions", "sessionlist", "history":
		return Command{Kind: CommandSessions, Raw: trimmed}
	case "session", "open", "goto":
		return Command{Kind: CommandSession, Arg: arg, Raw: trimmed}
	case "cancel", "stop":
		return Command{Kind: CommandCancel, Raw: trimmed}
	case "whoami", "me", "who":
		return Command{Kind: CommandWhoAmI, Raw: trimmed}
	default:
		return Command{Kind: CommandUnknown, Arg: head, Raw: trimmed}
	}
}

// helpText is the /help reply.
const helpText = "**A2A Agent Hub 助手**\n" +
	"直接发送消息即可与当前 Agent 对话。\n\n" +
	"可用命令：\n" +
	"• `/help` — 显示本帮助\n" +
	"• `/agents` — 列出可用 Agent\n" +
	"• `/agent <名称或ID>` — 切换当前会话使用的 Agent\n" +
	"• `/sessions` — 列出当前 Agent 的最近会话（可切换）\n" +
	"• `/session <ID或标题>` — 切换到指定 Session（继续其上下文）\n" +
	"• `/new` — 开始新对话（清空上下文）\n" +
	"• `/cancel` — 取消正在进行的回复或等待中的确认\n" +
	"• `/whoami` — 查看当前账号信息\n\n" +
	"群聊中需要 @我 才会回应；支持文本与富文本消息。"
