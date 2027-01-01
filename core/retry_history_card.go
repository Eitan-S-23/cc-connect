package core

import (
	"strconv"
	"strings"
)

const (
	MsgRetryCleanupReceiptCommitted  MsgKey = "retry_cleanup_receipt_committed"
	MsgRetryCleanupTitle             MsgKey = "retry_cleanup_title"
	MsgRetryCleanupDescription       MsgKey = "retry_cleanup_description"
	MsgRetryCleanupStatus            MsgKey = "retry_cleanup_status"
	MsgRetryCleanupEnable            MsgKey = "retry_cleanup_enable"
	MsgRetryCleanupDisable           MsgKey = "retry_cleanup_disable"
	MsgRetryCleanupSaved             MsgKey = "retry_cleanup_saved"
	MsgRetryCleanupUsage             MsgKey = "retry_cleanup_usage"
	MsgRetryCleanupDone              MsgKey = "retry_cleanup_done"
	MsgRetryCleanupFailed            MsgKey = "retry_cleanup_failed"
	MsgRetryCleanupUnsafe            MsgKey = "retry_cleanup_unsafe"
	MsgRetryCleanupUnsupported       MsgKey = "retry_cleanup_unsupported"
	MsgRetryCleanupBackupFull        MsgKey = "retry_cleanup_backup_full"
	MsgRetryCleanupDiskFull          MsgKey = "retry_cleanup_disk_full"
	MsgRetryCleanupUnconfirmed       MsgKey = "retry_cleanup_unconfirmed"
	MsgRetryCleanupReceiptFull       MsgKey = "retry_cleanup_receipt_full"
	MsgRetryCleanupReceiptSaveFailed MsgKey = "retry_cleanup_receipt_save_failed"
	MsgRetryCleanupPendingHelp       MsgKey = "retry_cleanup_pending_help"
	MsgRetryCleanupNoPending         MsgKey = "retry_cleanup_no_pending"
	MsgRetryCleanupRetry             MsgKey = "retry_cleanup_retry"
	MsgRetryCleanupRetryStarted      MsgKey = "retry_cleanup_retry_started"
	MsgRetryCleanupNoChanges         MsgKey = "retry_cleanup_no_changes"
	MsgRetryCleanupBusy              MsgKey = "retry_cleanup_busy"
	MsgRetryCleanupForget            MsgKey = "retry_cleanup_forget"
	MsgRetryCleanupForgetWarning     MsgKey = "retry_cleanup_forget_warning"
	MsgRetryCleanupForgotten         MsgKey = "retry_cleanup_forgotten"
	MsgRetryCleanupBudget            MsgKey = "retry_cleanup_budget"
	MsgRetryCleanupReceiptInfo       MsgKey = "retry_cleanup_receipt_info"
	MsgRetryCleanupReceiptStale      MsgKey = "retry_cleanup_receipt_stale"
	MsgRetryCleanupLocalSync         MsgKey = "retry_cleanup_local_sync"
	MsgRetryCleanupLocalSynced       MsgKey = "retry_cleanup_local_synced"
	MsgRetryCleanupLocalSyncFailed   MsgKey = "retry_cleanup_local_sync_failed"
)

var retryCleanupMessages = map[MsgKey]map[Language]string{
	MsgRetryCleanupReceiptCommitted:  relayWords("Native cleanup already committed; only local history synchronization and receipt settlement remain. Sync local history or discard this receipt. Do not run native cleanup again.", "原生清理已提交，仅本地历史同步和回执结算未完成。请仅同步本地历史或放弃此回执，不再次执行原生清理。", "原生整理已提交，只有本地歷史同步及回執結算未完成。請只同步本地歷史或放棄此回執，不再次執行原生整理。", "ネイティブ整理は反映済みです。ローカル履歴の同期と記録の確定だけを行うか、記録を破棄してください。ネイティブ整理は再実行しません。", "La limpieza nativa ya está aplicada; solo quedan sincronizar el historial local y cerrar el recibo. Sincronice o descarte el recibo. No repita la limpieza nativa."),
	MsgRetryCleanupLocalSync:         relayWords("Sync local history only", "仅同步本地历史", "只同步本地歷史", "ローカル履歴のみ同期", "Sincronizar solo historial local"),
	MsgRetryCleanupLocalSynced:       relayWords("Local history synchronization settled: %d proven retry records updated. Original requests, manual supplements, successful replies and unknown records are retained.", "本地历史同步结算完成：处理 %d 条已确认重试记录。保留原请求、手动补充、成功回复和未确认记录。", "本地歷史同步結算完成：處理 %d 條已確認重試記錄。保留原請求、手動補充、成功回覆及未確認記錄。", "ローカル履歴の同期を確定しました（確認済み再試行%d件）。元の要求、手動追記、成功応答、不明な記録は保持します。", "Sincronización local cerrada: %d registros de reintento verificados actualizados. Se conservan solicitudes originales, notas manuales, respuestas exitosas y registros inciertos."),
	MsgRetryCleanupLocalSyncFailed:   relayWords("Native cleanup already committed, but local history or receipt settlement failed. The receipt is retained; retry local synchronization only, never successful work or native cleanup.", "原生清理已提交，但本地历史同步或回执结算失败。保留回执；请仅重试本地同步，不重跑成功任务或原生清理。", "原生整理已提交，但本地歷史同步或回執結算失敗。保留回執；請只重試本地同步，不重跑成功工作或原生整理。", "ネイティブ整理は反映済みですが、ローカル同期または記録の確定に失敗しました。記録を保持し、同期だけを再試行してください。成功作業やネイティブ整理は再実行しません。", "La limpieza nativa ya se aplicó, pero falló la sincronización local o el cierre. Se conserva el recibo; reintente solo la sincronización, nunca el trabajo exitoso ni la limpieza nativa."),
	MsgRetryCleanupBackupFull:        relayWords("Retry cleanup was skipped: this thread's retry-backup limit would be exceeded. Other threads and encrypted-repair backups do not consume this limit. History and existing backups are retained.", "已跳过重试清理：本线程的重试备份将超过限额。其他线程和加密修复备份不占用此额度。保留历史及已有备份。", "已略過重試整理：本執行緒的重試備份將超過限額。其他執行緒及加密修復備份不占用此額度。保留歷史及既有備份。", "このスレッドの再試行バックアップ上限を超えるため整理を省略しました。他のスレッドや暗号修復のコピーは含みません。履歴と既存コピーを保持します。", "Limpieza omitida: se excedería el límite de copias de reintento de este hilo. Otros hilos y reparaciones cifradas no cuentan. Se conservan historial y copias."),
	MsgRetryCleanupDiskFull:          relayWords("Retry cleanup was skipped: insufficient free disk space for backup, atomic replacement and rollback. History and existing backups are retained.", "已跳过重试清理：磁盘剩余空间不足以完成备份、原子替换和回滚。保留历史及已有备份。", "已略過重試整理：磁碟剩餘空間不足以完成備份、原子替換及回復。保留歷史及既有備份。", "バックアップ・置換・復元に必要なディスク空き容量が不足しています。履歴と既存コピーを保持します。", "Limpieza omitida: falta espacio libre para copia, sustitución atómica y recuperación. Se conservan historial y copias."),
	MsgRetryCleanupUnconfirmed:       relayWords("Retry cleanup was skipped: the exact successful native turn could not be verified. Manual supplements and all unconfirmed history are retained.", "已跳过重试清理：无法核验确切的原生成功回合。保留手动补充和全部未确认历史。", "已略過重試整理：無法核驗確切的原生成功回合。保留手動補充及所有未確認歷史。", "成功したネイティブ回合を正確に確認できません。追加入力と不明な履歴を保持します。", "Limpieza omitida: no se pudo verificar el turno nativo exitoso exacto. Se conservan notas manuales y todo historial incierto."),
	MsgRetryCleanupReceiptFull:       relayWords("This conversation already has four pending cleanup receipts. Inspect or explicitly discard a receipt before adding more; existing evidence was not evicted.", "本会话已有四份待处理清理回执。请先查看或明确放弃其中一份；不会自动移除已有证据。", "本對話已有四份待處理整理回執。請先查看或明確放棄其中一份；不會自動移除既有證據。", "この会話には保留中の整理記録が4件あります。確認または明示的に破棄してください。既存証拠は自動削除しません。", "Esta conversación ya tiene cuatro recibos pendientes. Revise o descarte uno explícitamente; no se eliminó evidencia existente."),
	MsgRetryCleanupReceiptSaveFailed: relayWords("Could not save or settle the cleanup receipt. Inspect the session before continuing; native history and existing backups are retained. Successful work is not replayed.", "无法保存或结算清理回执。继续前请检查会话；保留原生历史及已有备份，不重跑成功任务。", "無法儲存或結算整理回執。繼續前請檢查對話；保留原生歷史及既有備份，不重跑成功工作。", "整理記録の保存・確定ができません。再開前に確認してください。履歴とコピーを保持し、成功した作業は再実行しません。", "No se pudo guardar o cerrar el recibo. Revise la sesión antes de continuar; se conservan historial y copias. No se repite trabajo exitoso."),
	MsgRetryCleanupPendingHelp:       relayWords("/queue cleanup pending shows retained maintenance evidence; /queue cleanup retry <id> retries uncommitted native cleanup, while /queue cleanup settle <id> synchronizes local history only after a committed cleanup. Neither replays successful work nor resumes paused tasks.", "/queue cleanup pending 查看保留的维护证据；/queue cleanup retry <id> 仅重试未提交的原生清理；/queue cleanup settle <id> 仅同步已提交清理的本地历史。均不重跑成功任务，也不恢复暂停任务。", "/queue cleanup pending 查看保留的維護證據；/queue cleanup retry <id> 只重試未提交的原生整理；/queue cleanup settle <id> 只同步已提交整理的本地歷史。均不重跑成功工作，也不恢復暫停工作。", "/queue cleanup pending で保留証拠を確認し、/queue cleanup retry <id> で未反映のネイティブ整理を再試行します。/queue cleanup settle <id> は反映済み整理のローカル履歴だけを同期します。成功作業や停止中のタスクは再開しません。", "/queue cleanup pending muestra la evidencia; /queue cleanup retry <id> reintenta la limpieza nativa pendiente; /queue cleanup settle <id> sincroniza solo el historial local tras una limpieza aplicada. No repiten trabajo exitoso ni reanudan tareas pausadas."),
	MsgRetryCleanupNoPending:         relayWords("No pending retry cleanup evidence in this selected conversation.", "当前选中会话没有待处理的重试清理证据。", "目前選取對話沒有待處理的重試整理證據。", "選択中の会話に保留中の再試行整理記録はありません。", "No hay evidencia de limpieza pendiente en la conversación seleccionada."),
	MsgRetryCleanupRetry:             relayWords("Retry cleanup only", "仅重试清理", "只重試整理", "整理のみ再試行", "Reintentar solo limpieza"),
	MsgRetryCleanupRetryStarted:      relayWords("Cleanup maintenance is being checked. No work prompt is sent and paused tasks remain paused.", "正在核验清理维护。不发送工作提示词，暂停任务保持暂停。", "正在核驗整理維護。不傳送工作提示詞，暫停工作維持暫停。", "整理の検証中です。作業入力は送信せず、停止タスクを再開しません。", "Se verifica el mantenimiento. No se envía una tarea al modelo ni se reanudan tareas pausadas."),
	MsgRetryCleanupNoChanges:         relayWords("No proven pure-failure content could be shortened. History is retained; this settled chain will not be retried automatically.", "没有可安全缩短的已确认纯失败内容。保留历史，不再自动重复清理已结算的重试链。", "沒有可安全縮短的已確認純失敗內容。保留歷史，不再自動重複整理已結算的重試鏈。", "安全に短縮できる失敗内容はありません。履歴を保持し、確定した再試行列を自動で再整理しません。", "No hay fallos puros verificables que acortar. Se conserva el historial y no se reintenta automáticamente la cadena cerrada."),
	MsgRetryCleanupBusy:              relayWords("Wait until this conversation is idle before retrying maintenance or discarding a receipt.", "请等本会话空闲后再重试维护或放弃回执。", "請等本對話閒置後再重試維護或放棄回執。", "会話が待機状態になるまで、整理の再試行・記録破棄をお待ちください。", "Espere a que la conversación esté libre antes de reintentar o descartar un recibo."),
	MsgRetryCleanupForget:            relayWords("Discard receipt only", "仅放弃回执", "只放棄回執", "記録のみ破棄", "Descartar solo recibo"),
	MsgRetryCleanupForgetWarning:     relayWords("Discard this maintenance receipt? Native history and all backups remain unchanged; this removes only retained retry evidence.", "放弃这份维护回执？原生历史和全部备份不变，只移除保留的重试证据。", "放棄這份維護回執？原生歷史及所有備份不變，只移除保留的重試證據。", "この整理記録を破棄しますか？履歴と全バックアップは変更せず、保留証拠だけを除きます。", "¿Descartar este recibo? El historial y las copias no cambian; solo se elimina la evidencia retenida."),
	MsgRetryCleanupForgotten:         relayWords("Maintenance receipt discarded. Native history and backups were not changed.", "已放弃维护回执，未改动原生历史或备份。", "已放棄維護回執，未變更原生歷史或備份。", "整理記録を破棄しました。履歴とコピーは変更していません。", "Recibo descartado. No se modificaron historial ni copias."),
	MsgRetryCleanupBudget:            relayWords("Retry-backup limit: %d MiB per native thread; default 512. /queue cleanup budget <MiB> sets 16-16384 for this bot. Other-thread and encrypted-repair backups are excluded; actual free space is checked separately.", "重试备份限额：每个原生线程 %d MiB，默认 512。/queue cleanup budget <MiB> 为本机器人设置 16-16384。其他线程和加密修复备份不计入，另行检查实际磁盘余量。", "重試備份限額：每個原生執行緒 %d MiB，預設 512。/queue cleanup budget <MiB> 為本機器人設定 16-16384。其他執行緒及加密修復備份不計入，另行檢查實際磁碟餘量。", "再試行コピー上限：スレッドごと%d MiB（既定512）。/queue cleanup budget <MiB> でこのボットを16-16384に設定。他のスレッド・暗号修復は除外し、空き容量を別途確認します。", "Límite de copias: %d MiB por hilo (512 por defecto). /queue cleanup budget <MiB> fija 16-16384 para este bot. Otras copias no cuentan; se comprueba el espacio libre por separado."),
	MsgRetryCleanupReceiptInfo:       relayWords("Receipt %s; thread %s; attempts %d\n%s", "回执 %s；线程 %s；维护尝试 %d 次\n%s", "回執 %s；執行緒 %s；維護嘗試 %d 次\n%s", "記録%s・スレッド%s・試行%d回\n%s", "Recibo %s; hilo %s; intentos %d\n%s"),
	MsgRetryCleanupReceiptStale:      relayWords("Select the original thread, workspace and provider before retrying this receipt. Discarding a receipt never edits history or backups.", "重试此回执前须选回原线程、工作目录和服务商。放弃回执不会修改历史或备份。", "重試此回執前須選回原執行緒、工作目錄及服務商。放棄回執不會變更歷史或備份。", "再試行前に元のスレッド・作業先・プロバイダーを選択してください。記録破棄は履歴やコピーを変更しません。", "Seleccione el hilo, directorio y proveedor originales antes de reintentar. Descartar no modifica historial ni copias."),
	MsgRetryCleanupTitle:             relayWords("Retry Cleanup", "重试清理", "重試清理", "再試行履歴の整理", "Limpieza de reintentos"),
	MsgRetryCleanupDescription:       relayWords("OFF by default, independent of quota display and automatic retry. After a native success, clean only proven pure failures and automatic duplicate inputs from the same retry chain. Keep the original request, manual supplements, useful output, tools and thread ID. Back up before cleanup. Unknown history is retained. Queue counts remain total executions (maximum 999), not retries until success.", "默认关闭，与额度显示、自动重试开关独立。原生回合成功后，仅清理同一重试链内可证明的纯失败内容和自动重复输入；保留原请求、手动补充、有效输出、工具记录和线程 ID，清理前备份。无法确认的记录保留。队列次数仍是总执行次数（最多 999），不是重试直到成功。", "預設關閉，與額度顯示、自動重試開關獨立。原生回合成功後，只整理同一重試鏈內可證明的純失敗內容及自動重複輸入；保留原請求、手動補充、有效輸出、工具記錄及執行緒 ID，先備份。無法確認的記錄保留。佇列次數仍是總執行次數（最多 999）。", "初期状態は無効です。残高表示・自動再試行とは独立し、成功後に同じ再試行列の明確な失敗だけを整理します。元の要求・手動追記・有用な出力・ツール・IDを保持し、先にバックアップします。不明な履歴は保持します。回数は合計実行数（最大999）です。", "Desactivada por defecto e independiente de cuota y reintentos. Tras un éxito nativo, limpia solo fallos puros e inputs automáticos duplicados de la misma cadena. Conserva solicitud original, notas manuales, resultados útiles, herramientas e ID; crea copia primero. Conserva datos inciertos. El máximo 999 es el total de ejecuciones."),
	MsgRetryCleanupStatus:            relayWords("Cleanup after success: %s", "成功后重试清理：%s", "成功後重試清理：%s", "成功後の整理：%s", "Limpieza tras éxito: %s"),
	MsgRetryCleanupEnable:            relayWords("Enable Cleanup After Success", "开启成功后清理", "開啟成功後整理", "成功後の整理を有効化", "Activar limpieza tras éxito"),
	MsgRetryCleanupDisable:           relayWords("Disable Cleanup After Success", "关闭成功后清理", "關閉成功後整理", "成功後の整理を無効化", "Desactivar limpieza tras éxito"),
	MsgRetryCleanupSaved:             relayWords("Saved for this bot only. No conversation was cleaned by changing this switch.", "已仅为当前机器人保存；切换开关本身不会清理会话。", "已只為目前機器人儲存；切換開關本身不會整理會話。", "このボットの設定を保存しました。切替だけでは履歴を変更しません。", "Guardado solo para este bot. Cambiar el ajuste no limpia sesiones."),
	MsgRetryCleanupUsage:             relayWords("/queue settings opens cleanup settings; /queue cleanup on|off or /autoretry cleanup on|off changes the switch. Initial native support: Claude Code and Codex.", "/queue settings 打开清理设置；/queue cleanup on|off 或 /autoretry cleanup on|off 切换开关。首批支持 Claude Code 和 Codex。", "/queue settings 開啟整理設定；/queue cleanup on|off 或 /autoretry cleanup on|off 切換開關。首批支援 Claude Code 及 Codex。", "/queue settings で設定し、/queue cleanup on|off または /autoretry cleanup on|off で切り替えます。Claude Code・Codexに対応。", "/queue settings abre ajustes; /queue cleanup on|off o /autoretry cleanup on|off cambia el ajuste. Soporta Claude Code y Codex."),
	MsgRetryCleanupDone:              relayWords("Retry cleanup: %d automatic inputs and %d failure texts; %d bytes removed from model context. Thread %s is unchanged. Backup: %s", "重试清理完成：%d 个自动重复输入、%d 处失败文本，模型上下文减少 %d 字节。原线程 %s 不变。备份：%s", "重試整理完成：%d 個自動重複輸入、%d 處失敗文字，上下文減少 %d 位元組。原執行緒 %s 不變。備份：%s", "再試行入力%d件・失敗文%d件（%dバイト）を整理しました。ID %s は変更しません。バックアップ：%s", "Limpieza: %d inputs automáticos y %d textos de fallo; %d bytes eliminados del contexto. ID %s intacto. Copia: %s"),
	MsgRetryCleanupFailed:            relayWords("Retry cleanup was not completed: native history could not be safely verified/repaired. Unconfirmed content is retained; check the existing backup if a repair failed. Successful work is not replayed.", "重试清理未完成：无法安全核验或修复原生历史，未确认的内容保留；如修复失败，请检查保留的备份。不会重跑已成功的工作。", "重試整理未完成：無法安全核驗或修復原生歷史，未確認的內容保留；修復失敗時請檢查備份。不會重跑成功的工作。", "履歴を安全に確認・修復できず、整理は完了しませんでした。不明な内容は保持します。成功した作業は再実行しません。", "No se completó la limpieza: el historial no pudo verificarse/repararse con seguridad. Se conserva lo incierto y las copias. No se repite el trabajo exitoso."),
	MsgRetryCleanupUnsafe:            relayWords("Could not safely close/resume this exact native thread. The ID is retained; no new thread or work prompt was created. Use /stop and inspect the session before continuing.", "无法安全关闭或恢复此原生线程。已保留原 ID，未新建线程、未代发工作消息。请先 /stop 并检查会话，再继续。", "無法安全關閉或恢復此原生執行緒。保留原 ID，未建立新執行緒或代發工作訊息。請先 /stop 並檢查會話。", "同じIDの終了・復帰を安全に確認できません。IDを保持し、新規会話や作業は作成しません。/stop で確認してください。", "No se pudo cerrar/reanudar ese hilo de forma segura. Se conserva el ID sin crear hilo ni enviar trabajo. Use /stop y revise la sesión."),
	MsgRetryCleanupUnsupported:       relayWords("This agent/runtime cannot prove native retry history; it will retain unconfirmed records.", "当前 Agent/运行时无法证明原生重试历史，将保留未确认记录。", "目前 Agent／執行環境無法證明原生重試歷史，將保留未確認記錄。", "この実行環境では再試行履歴を確認できず、不明な記録を保持します。", "Este agente no puede verificar el historial nativo; conserva datos inciertos."),
}

func (e *Engine) retryCleanupCommandCard(agent Agent, user string, args []string) *Card {
	feedback := ""
	if len(args) > 0 {
		switch {
		case len(args) == 2 && args[0] == "budget":
			value, err := strconv.Atoi(args[1])
			if user == "" || !e.isAdmin(user) {
				feedback = e.i18n.Tf(MsgAdminRequired, "/queue cleanup budget")
			} else if err != nil || value < 16 || value > 16384 || e.projectState == nil {
				feedback = e.i18n.T(MsgRetryCleanupUsage)
			} else if err := e.projectState.SetRetryCleanupBackupMiB(value); err != nil {
				feedback = e.i18n.T(MsgNotifySaveFailed)
			} else {
				feedback = e.i18n.T(MsgRetryCleanupSaved)
			}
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
		Markdown(e.i18n.Tf(MsgRetryCleanupStatus, e.i18n.T(map[bool]MsgKey{true: MsgQuotaOn, false: MsgQuotaOff}[e.retryCleanupEnabled()]))).
		Markdown(e.i18n.Tf(MsgRetryCleanupBudget, e.retryCleanupBudget()>>20))
	if feedback != "" {
		card.Markdown(feedback)
	}
	if _, ok := agent.(SessionRetryHistoryCleaner); agent != nil && !ok {
		card.Note(e.i18n.T(MsgRetryCleanupUnsupported))
	}
	return card.Buttons(PrimaryBtn(e.i18n.T(MsgRetryCleanupEnable), "cmd:/queue cleanup on")).
		Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupDisable), "cmd:/queue cleanup off")).
		Buttons(DefaultBtn(e.i18n.T(MsgRetryCleanupRetry), "cmd:/queue cleanup pending")).
		Buttons(DefaultBtn(e.i18n.T(qBack), "cmd:/queue")).Note(e.i18n.T(MsgRetryCleanupUsage)).Build()
}

func isRetryCleanupSettings(args []string) bool {
	return len(args) > 0 && (strings.EqualFold(args[0], "settings") || strings.EqualFold(args[0], "cleanup"))
}
