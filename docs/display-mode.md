# Reply display

Use `/display` to open the current bot's display card. Select `legacy` for
standard replies or `rich` for a single rich card with reasoning/tools, elapsed
time and the final completion timestamp. `/display legacy`, `/display rich` and
`/display reset` are equivalent text commands. A verified administrator must
change the setting; viewing it follows the normal command policy.

The choice applies to every chat of this project from its next turn. It survives
restart in the project's state file, independently of other bots. Reset removes
the override and uses `[projects.display].card_mode`, then `[display].card_mode`,
then `legacy`. Config reload does not remove an explicit runtime override.
Platforms without rich-card support retain their ordinary reply presentation.

Rich-mode completion time is captured once when cc-connect receives the final
successful agent result. It is not the time Feishu delivers or reads the message.
Updates, overflow cards and retries reuse that timestamp. Failed/stopped turns
do not advertise successful completion. `reply_footer = false` hides the footer,
including elapsed time and completion time. Legacy presentation is unchanged.

Completion time is added below the existing metrics. When the agent reports
usage, rich cards retain `out` (output tokens), `in` (input tokens), `cw` (cache
write), `cr` (cache read), and `ctx` (context occupied). Zero cache counts remain
visible. If the context window is unknown, token counts still appear but no
context percentage is invented.

The default completion timezone is `Asia/Shanghai` (UTC+08:00), independent of
the server timezone. Set `completion_timezone = "UTC"`, `"Local"` or an IANA
timezone under global/project `display` to change it. Invalid names fail config
validation. The offset is always displayed. `/config reload` reloads this setting.

`/config set mode full|compact|quiet` controls intermediate message verbosity;
`/mode` controls agent permissions. Neither selects the card format.
