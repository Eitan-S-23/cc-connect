package core

import "strings"

const (
	MsgRetryCleanupTitle       MsgKey = "retry_cleanup_title"
	MsgRetryCleanupDescription MsgKey = "retry_cleanup_description"
	MsgRetryCleanupStatus      MsgKey = "retry_cleanup_status"
	MsgRetryCleanupEnable      MsgKey = "retry_cleanup_enable"
	MsgRetryCleanupDisable     MsgKey = "retry_cleanup_disable"
	MsgRetryCleanupSaved       MsgKey = "retry_cleanup_saved"
	MsgRetryCleanupUsage       MsgKey = "retry_cleanup_usage"
	MsgRetryCleanupDone        MsgKey = "retry_cleanup_done"
	MsgRetryCleanupFailed      MsgKey = "retry_cleanup_failed"
	MsgRetryCleanupUnsafe      MsgKey = "retry_cleanup_unsafe"
	MsgRetryCleanupUnsupported MsgKey = "retry_cleanup_unsupported"
	MsgRetryCleanupBackupFull  MsgKey = "retry_cleanup_backup_full"
)

var retryCleanupMessages = map[MsgKey]map[Language]string{
	MsgRetryCleanupBackupFull:  relayWords("Retry cleanup was skipped: the backup directory would exceed 512 MiB. History and existing backups are retained; no successful work is replayed.", "已跳过重试清理：备份目录将超过 512 MiB。保留历史及已有备份，不重跑已成功的工作。", "已略過重試整理：備份目錄將超過 512 MiB。保留歷史與既有備份，不重跑成功的工作。", "バックアップが512 MiBを超えるため整理を省略しました。履歴と既存バックアップを保持し、成功した作業は再実行しません。", "Limpieza omitida: las copias superarían 512 MiB. Se conservan el historial y las copias existentes; no se repite el trabajo exitoso."),
	MsgRetryCleanupTitle:       relayWords("Retry Cleanup", "重试清理", "重試清理", "再試行履歴の整理", "Limpieza de reintentos"),
	MsgRetryCleanupDescription: relayWords("OFF by default, independent of quota display and automatic retry. After a native success, clean only proven pure failures and automatic duplicate inputs from the same retry chain. Keep the original request, manual supplements, useful output, tools and thread ID. Back up before cleanup. Unknown history is retained. Queue counts remain total executions (maximum 999), not retries until success.", "默认关闭，与额度显示、自动重试开关独立。原生回合成功后，仅清理同一重试链内可证明的纯失败内容和自动重复输入；保留原请求、手动补充、有效输出、工具记录和线程 ID，清理前备份。无法确认的记录保留。队列次数仍是总执行次数（最多 999），不是重试直到成功。", "預設關閉，與額度顯示、自動重試開關獨立。原生回合成功後，只整理同一重試鏈內可證明的純失敗內容及自動重複輸入；保留原請求、手動補充、有效輸出、工具記錄及執行緒 ID，先備份。無法確認的記錄保留。佇列次數仍是總執行次數（最多 999）。", "初期状態は無効です。残高表示・自動再試行とは独立し、成功後に同じ再試行列の明確な失敗だけを整理します。元の要求・手動追記・有用な出力・ツール・IDを保持し、先にバックアップします。不明な履歴は保持します。回数は合計実行数（最大999）です。", "Desactivada por defecto e independiente de cuota y reintentos. Tras un éxito nativo, limpia solo fallos puros e inputs automáticos duplicados de la misma cadena. Conserva solicitud original, notas manuales, resultados útiles, herramientas e ID; crea copia primero. Conserva datos inciertos. El máximo 999 es el total de ejecuciones."),
	MsgRetryCleanupStatus:      relayWords("Cleanup after success: %s", "成功后重试清理：%s", "成功後重試清理：%s", "成功後の整理：%s", "Limpieza tras éxito: %s"),
	MsgRetryCleanupEnable:      relayWords("Enable Cleanup After Success", "开启成功后清理", "開啟成功後整理", "成功後の整理を有効化", "Activar limpieza tras éxito"),
	MsgRetryCleanupDisable:     relayWords("Disable Cleanup After Success", "关闭成功后清理", "關閉成功後整理", "成功後の整理を無効化", "Desactivar limpieza tras éxito"),
	MsgRetryCleanupSaved:       relayWords("Saved for this bot only. No conversation was cleaned by changing this switch.", "已仅为当前机器人保存；切换开关本身不会清理会话。", "已只為目前機器人儲存；切換開關本身不會整理會話。", "このボットの設定を保存しました。切替だけでは履歴を変更しません。", "Guardado solo para este bot. Cambiar el ajuste no limpia sesiones."),
	MsgRetryCleanupUsage:       relayWords("/queue settings opens cleanup settings; /queue cleanup on|off or /autoretry cleanup on|off changes the switch. Initial native support: Claude Code and Codex.", "/queue settings 打开清理设置；/queue cleanup on|off 或 /autoretry cleanup on|off 切换开关。首批支持 Claude Code 和 Codex。", "/queue settings 開啟整理設定；/queue cleanup on|off 或 /autoretry cleanup on|off 切換開關。首批支援 Claude Code 及 Codex。", "/queue settings で設定し、/queue cleanup on|off または /autoretry cleanup on|off で切り替えます。Claude Code・Codexに対応。", "/queue settings abre ajustes; /queue cleanup on|off o /autoretry cleanup on|off cambia el ajuste. Soporta Claude Code y Codex."),
	MsgRetryCleanupDone:        relayWords("Retry cleanup: %d automatic inputs and %d failure texts; %d bytes removed from model context. Thread %s is unchanged. Backup: %s", "重试清理完成：%d 个自动重复输入、%d 处失败文本，模型上下文减少 %d 字节。原线程 %s 不变。备份：%s", "重試整理完成：%d 個自動重複輸入、%d 處失敗文字，上下文減少 %d 位元組。原執行緒 %s 不變。備份：%s", "再試行入力%d件・失敗文%d件（%dバイト）を整理しました。ID %s は変更しません。バックアップ：%s", "Limpieza: %d inputs automáticos y %d textos de fallo; %d bytes eliminados del contexto. ID %s intacto. Copia: %s"),
	MsgRetryCleanupFailed:      relayWords("Retry cleanup was not completed: native history could not be safely verified/repaired. Unconfirmed content is retained; check the existing backup if a repair failed. Successful work is not replayed.", "重试清理未完成：无法安全核验或修复原生历史，未确认的内容保留；如修复失败，请检查保留的备份。不会重跑已成功的工作。", "重試整理未完成：無法安全核驗或修復原生歷史，未確認的內容保留；修復失敗時請檢查備份。不會重跑成功的工作。", "履歴を安全に確認・修復できず、整理は完了しませんでした。不明な内容は保持します。成功した作業は再実行しません。", "No se completó la limpieza: el historial no pudo verificarse/repararse con seguridad. Se conserva lo incierto y las copias. No se repite el trabajo exitoso."),
	MsgRetryCleanupUnsafe:      relayWords("Could not safely close/resume this exact native thread. The ID is retained; no new thread or work prompt was created. Use /stop and inspect the session before continuing.", "无法安全关闭或恢复此原生线程。已保留原 ID，未新建线程、未代发工作消息。请先 /stop 并检查会话，再继续。", "無法安全關閉或恢復此原生執行緒。保留原 ID，未建立新執行緒或代發工作訊息。請先 /stop 並檢查會話。", "同じIDの終了・復帰を安全に確認できません。IDを保持し、新規会話や作業は作成しません。/stop で確認してください。", "No se pudo cerrar/reanudar ese hilo de forma segura. Se conserva el ID sin crear hilo ni enviar trabajo. Use /stop y revise la sesión."),
	MsgRetryCleanupUnsupported: relayWords("This agent/runtime cannot prove native retry history; it will retain unconfirmed records.", "当前 Agent/运行时无法证明原生重试历史，将保留未确认记录。", "目前 Agent／執行環境無法證明原生重試歷史，將保留未確認記錄。", "この実行環境では再試行履歴を確認できず、不明な記録を保持します。", "Este agente no puede verificar el historial nativo; conserva datos inciertos."),
}

func (e *Engine) retryCleanupCommandCard(agent Agent, user string, args []string) *Card {
	feedback := ""
	if len(args) > 0 {
		switch {
		case len(args) != 1 || args[0] != "on" && args[0] != "off":
			feedback = e.i18n.T(MsgRetryCleanupUsage)
		case user == "" || !e.isAdmin(user):
			feedback = e.i18n.Tf(MsgAdminRequired, "/queue cleanup")
		case e.projectState == nil:
			feedback = e.i18n.T(MsgNotifySaveFailed)
		default:
			if err := e.projectState.SetRetryCleanup(args[0] == "on"); err != nil {
				feedback = e.i18n.T(MsgNotifySaveFailed)
			} else {
				feedback = e.i18n.T(MsgRetryCleanupSaved)
			}
		}
	}
	card := NewCard().Title(e.i18n.T(MsgRetryCleanupTitle), "blue").Markdown(e.i18n.T(MsgRetryCleanupDescription)).
		Markdown(e.i18n.Tf(MsgRetryCleanupStatus, e.i18n.T(map[bool]MsgKey{true: MsgQuotaOn, false: MsgQuotaOff}[e.retryCleanupEnabled()])))
	if feedback != "" {
		card.Markdown(feedback)
	}
	if _, ok := agent.(SessionRetryHistoryCleaner); agent != nil && !ok {
		card.Note(e.i18n.T(MsgRetryCleanupUnsupported))
	}
	return card.Buttons(PrimaryBtn(e.i18n.T(MsgRetryCleanupEnable), "cmd:/queue cleanup on")).
		Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupDisable), "cmd:/queue cleanup off")).
		Buttons(DefaultBtn(e.i18n.T(qBack), "cmd:/queue")).Note(e.i18n.T(MsgRetryCleanupUsage)).Build()
}

func isRetryCleanupSettings(args []string) bool {
	return len(args) > 0 && (strings.EqualFold(args[0], "settings") || strings.EqualFold(args[0], "cleanup"))
}
