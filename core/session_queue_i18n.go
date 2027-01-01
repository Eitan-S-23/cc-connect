package core

const (
	qAdd                 MsgKey = "session_queue_add"
	qCreate              MsgKey = "session_queue_create"
	qCreated             MsgKey = "session_queue_created"
	qCreateHint          MsgKey = "session_queue_create_hint"
	qPrompt              MsgKey = "session_queue_prompt"
	qCreateState         MsgKey = "session_queue_create_state"
	qAlreadyAdded        MsgKey = "session_queue_already_added"
	qDraftLimit          MsgKey = "session_queue_draft_limit"
	qSaveHeld            MsgKey = "session_queue_save_held"
	qTitle               MsgKey = "queue"
	qAdded               MsgKey = "session_queue_added"
	qStale               MsgKey = "session_queue_stale"
	qWriteError          MsgKey = "session_queue_writeerror"
	qUnavailable         MsgKey = "session_queue_unavailable"
	qUnknown             MsgKey = "session_queue_unknown"
	qInvalid             MsgKey = "session_queue_invalid"
	qInvalidTime         MsgKey = "session_queue_invalid_time"
	qTextOnly            MsgKey = "session_queue_textonly"
	qClearWarn           MsgKey = "session_queue_clearwarn"
	qDeleteWarn          MsgKey = "session_queue_deletewarn"
	qRetryWarn           MsgKey = "session_queue_retrywarn"
	qSteerWarn           MsgKey = "session_queue_steerwarn"
	qSaved               MsgKey = "session_queue_saved"
	qRemoved             MsgKey = "session_queue_removed"
	qSearch              MsgKey = "session_queue_search"
	qDelete              MsgKey = "session_queue_delete"
	qEdit                MsgKey = "session_queue_edit"
	qTime                MsgKey = "session_queue_time"
	qCount               MsgKey = "session_queue_count"
	qPS                  MsgKey = "session_queue_ps"
	qSending             MsgKey = "session_queue_sending"
	qStopping            MsgKey = "session_queue_stopping"
	qRunning             MsgKey = "session_queue_running"
	qEditing             MsgKey = "session_queue_editing"
	qPaused              MsgKey = "session_queue_paused"
	qLater               MsgKey = "session_queue_later"
	qWaiting             MsgKey = "session_queue_waiting"
	qPick                MsgKey = "session_queue_pick"
	qEmpty               MsgKey = "session_queue_empty"
	qRefresh             MsgKey = "session_queue_refresh"
	qMedia               MsgKey = "session_queue_media"
	qProgress            MsgKey = "session_queue_progress"
	qInterval            MsgKey = "session_queue_interval"
	qResolve             MsgKey = "session_queue_resolve"
	qFirst               MsgKey = "session_queue_first"
	qUp                  MsgKey = "session_queue_up"
	qDown                MsgKey = "session_queue_down"
	qLast                MsgKey = "session_queue_last"
	qMove                MsgKey = "session_queue_move"
	qCancelRest          MsgKey = "session_queue_cancelrest"
	qResume              MsgKey = "session_queue_resume"
	qPause               MsgKey = "session_queue_pause"
	qHoldAll             MsgKey = "session_queue_holdall"
	qResumeAll           MsgKey = "session_queue_resumeall"
	qClear               MsgKey = "session_queue_clear"
	qConfirm             MsgKey = "session_queue_confirm"
	qBack                MsgKey = "session_queue_back"
	qSave                MsgKey = "session_queue_save"
	qEditHint            MsgKey = "session_queue_edithint"
	qSegment             MsgKey = "session_queue_segment"
	qCountHint           MsgKey = "session_queue_counthint"
	qIntervalHint        MsgKey = "session_queue_intervalhint"
	qFailure             MsgKey = "session_queue_failure"
	qContinue            MsgKey = "session_queue_continue"
	qDelay               MsgKey = "session_queue_delay"
	qIdle                MsgKey = "session_queue_idle"
	qPickTime            MsgKey = "session_queue_picktime"
	qPosition            MsgKey = "session_queue_position"
	qTarget              MsgKey = "session_queue_target"
	qSide                MsgKey = "session_queue_side"
	qBefore              MsgKey = "session_queue_before"
	qAfter               MsgKey = "session_queue_after"
	qAttachLabel         MsgKey = "session_queue_attach_label"
	qAttachHint          MsgKey = "session_queue_attach_hint"
	qAttachQueued        MsgKey = "session_queue_attach_queued"
	qPauseCondition      MsgKey = "session_queue_pause_condition"
	qPauseHint           MsgKey = "session_queue_pause_hint"
	qPauseOnError        MsgKey = "session_queue_pause_on_error"
	qPauseOnSuccess      MsgKey = "session_queue_pause_on_success"
	qPauseNever          MsgKey = "session_queue_pause_never"
	qNotify              MsgKey = "session_queue_notify"
	qNotifyMessage       MsgKey = "session_queue_notify_message"
	qNotifyMessageEvents MsgKey = "session_queue_notify_message_events"
	qNotifyMention       MsgKey = "session_queue_notify_mention"
	qNotifyMentionEvents MsgKey = "session_queue_notify_mention_events"
	qNotifyInherit       MsgKey = "session_queue_notify_inherit"
	qNotifyOff           MsgKey = "session_queue_notify_off"
	qNotifyCustom        MsgKey = "session_queue_notify_custom"
	qNotifyHint          MsgKey = "session_queue_notify_hint"
	qNoticeAdmitted      MsgKey = "session_queue_notice_admitted"
	qNoticeStarted       MsgKey = "session_queue_notice_started"
	qNoticeSucceeded     MsgKey = "session_queue_notice_succeeded"
	qNoticeFailed        MsgKey = "session_queue_notice_failed"
	qNoticePaused        MsgKey = "session_queue_notice_paused"
	qNoticeCompleted     MsgKey = "session_queue_notice_completed"
	qNoticeTaskAdmitted  MsgKey = "session_queue_notice_task_admitted"
	qNoticeRunStarted    MsgKey = "session_queue_notice_run_started"
	qNoticeRunSucceeded  MsgKey = "session_queue_notice_run_succeeded"
	qNoticeRunFailed     MsgKey = "session_queue_notice_run_failed"
	qNoticeTaskPaused    MsgKey = "session_queue_notice_task_paused"
	qNoticeTaskCompleted MsgKey = "session_queue_notice_task_completed"
)

var queueMessages = map[MsgKey]map[Language]string{
	qPauseCondition:      relayWords("Pause condition", "暂停条件", "暫停條件", "一時停止の条件", "Condicion de pausa"),
	qPauseHint:           relayWords("Conditions apply only to confirmed results. Unknown outcomes and safety holds still pause the task. Remaining runs are retained; exhausted tasks finish.", "条件仅用于明确结果；结果不明或触发安全保护时仍会暂停。暂停保留剩余次数，次数用完则结束。", "條件僅用於明確結果；結果不明或觸發安全保護時仍會暫停。暫停保留剩餘次數，次數用完則結束。", "条件は確定した結果だけに適用します。不明な結果や安全保護では停止します。残りの回数は保持し、全回数実行すると終了します。", "Las condiciones solo se aplican a resultados confirmados. Resultados desconocidos y protecciones aun pausan la tarea. Se conserva el resto; al agotarse termina."),
	qPauseOnError:        relayWords("On execution error", "发生错误", "發生錯誤", "実行エラー時", "Si ocurre un error"),
	qPauseOnSuccess:      relayWords("On successful response", "响应成功", "回應成功", "正常な応答時", "Si responde correctamente"),
	qPauseNever:          relayWords("No automatic pause", "不自动暂停", "不自動暫停", "自動停止しない", "Sin pausa automatica"),
	qNotify:              relayWords("Notifications", "通知设置", "通知設定", "通知設定", "Notificaciones"),
	qNotifyMessage:       relayWords("Send extra queue messages", "发送队列通知消息", "傳送佇列通知訊息", "追加のキュー通知を送る", "Enviar avisos de cola"),
	qNotifyMessageEvents: relayWords("Message events (custom mode)", "发送事件（仅自定义生效）", "傳送事件（僅自訂生效）", "通知するイベント（カスタムのみ）", "Eventos de mensaje (personalizado)"),
	qNotifyMention:       relayWords("Mention the task owner", "艾特任务所属用户", "提及工作所屬使用者", "タスクの依頼者をメンション", "Mencionar al propietario"),
	qNotifyMentionEvents: relayWords("Mention events (custom mode)", "艾特事件（仅自定义生效）", "提及事件（僅自訂生效）", "メンションするイベント（カスタムのみ）", "Eventos de mencion (personalizado)"),
	qNotifyInherit:       relayWords("Inherit Notify", "继承 Notify", "繼承 Notify", "Notify を継承", "Heredar Notify"),
	qNotifyOff:           relayWords("Off", "关闭", "關閉", "無効", "Desactivado"),
	qNotifyCustom:        relayWords("Custom events", "自定义事件", "自訂事件", "イベントを選ぶ", "Eventos personalizados"),
	qNotifyHint:          relayWords("These settings override Notify only for extra queue notices. Selected events apply in custom mode. Mentions require an enabled message. Agent replies, command receipts and necessary permission interactions stay unchanged.", "这些设置仅覆盖额外队列通知的 Notify；勾选事件仅在自定义模式生效。只有允许发送的消息才会艾特。Agent 回复、操作回执和必要权限交互不受影响。", "這些設定僅覆寫額外佇列通知的 Notify；勾選事件僅在自訂模式生效。只有允許傳送的訊息才會提及。Agent 回應、操作回執及必要權限互動不受影響。", "追加のキュー通知だけで Notify を上書きします。選択はカスタム時のみ有効です。通知を送る場合だけメンションします。Agent の応答、操作結果、必要な権限確認は変わりません。", "Solo reemplaza Notify en avisos adicionales de cola. Los eventos se aplican en modo personalizado. Mencionar requiere enviar el mensaje. No cambia respuestas, recibos ni permisos necesarios."),
	qNoticeAdmitted:      relayWords("Queued", "入队", "加入佇列", "キューに追加", "Agregada a la cola"),
	qNoticeStarted:       relayWords("Run started", "开始执行", "開始執行", "実行開始", "Inicio de ejecucion"),
	qNoticeSucceeded:     relayWords("Run succeeded", "单轮成功", "單輪成功", "今回の実行成功", "Ejecucion correcta"),
	qNoticeFailed:        relayWords("Run failed", "单轮失败", "單輪失敗", "今回の実行失敗", "Ejecucion fallida"),
	qNoticePaused:        relayWords("Task paused", "触发暂停", "觸發暫停", "タスク一時停止", "Tarea en pausa"),
	qNoticeCompleted:     relayWords("All runs finished", "全部执行完毕", "全部執行完畢", "全回数の実行完了", "Todas las ejecuciones terminadas"),
	qNoticeTaskAdmitted:  relayWords("Queue task admitted: %d total runs.", "任务已入队，共执行 %d 次。", "工作已加入佇列，共執行 %d 次。", "タスクを追加しました。合計 %d 回です。", "Tarea agregada: %d ejecuciones en total."),
	qNoticeRunStarted:    relayWords("Queue run started: %d/%d.", "队列开始执行第 %d/%d 轮。", "佇列開始執行第 %d/%d 回合。", "キューの実行を開始：%d/%d。", "Ejecucion de cola iniciada: %d/%d."),
	qNoticeRunSucceeded:  relayWords("Queue run succeeded: %d/%d.", "队列第 %d/%d 轮响应成功。", "佇列第 %d/%d 回合回應成功。", "キューの実行成功：%d/%d。", "Ejecucion de cola correcta: %d/%d."),
	qNoticeRunFailed:     relayWords("Queue run failed: %d/%d.", "队列第 %d/%d 轮执行失败。", "佇列第 %d/%d 回合執行失敗。", "キューの実行失敗：%d/%d。", "Ejecucion de cola fallida: %d/%d."),
	qNoticeTaskPaused:    relayWords("Queue task paused: %d/%d runs executed. Remaining runs are retained.", "队列任务已暂停，已执行 %d/%d 轮，保留剩余次数。", "佇列工作已暫停，已執行 %d/%d 回合，保留剩餘次數。", "キューを一時停止：%d/%d 回実行済み。残りは保持します。", "Tarea de cola en pausa: %d/%d ejecuciones realizadas. Se conserva el resto."),
	qNoticeTaskCompleted: relayWords("Queue task finished: %d/%d runs executed, %d failed.", "队列任务已执行完毕：%d/%d 轮，失败 %d 轮。", "佇列工作已執行完畢：%d/%d 回合，失敗 %d 回合。", "キューの全回数完了：%d/%d 回、失敗 %d 回。", "Tarea de cola terminada: %d/%d ejecuciones, %d fallidas."),
	qAdd:                 relayWords("Add task", "添加任务", "新增工作", "タスクを追加", "Agregar tarea"),
	qCreate:              relayWords("Confirm & queue", "确认入队", "確認加入佇列", "確認して追加", "Confirmar y agregar"),
	qCreated:             relayWords("Task queued with your settings", "任务已按设置入队", "工作已依設定加入佇列", "設定どおりに追加しました", "Tarea agregada con tu configuracion"),
	qCreateHint:          relayWords("Nothing runs until you confirm. Total runs include the first run. Existing tasks keep running. This form expires after 30 minutes.", "确认后才入队；总次数包含首次执行。填写期间其他任务正常运行，表单 30 分钟后失效。", "確認後才加入佇列；總次數包含首次執行。填寫期間其他工作正常執行，表單 30 分鐘後失效。", "確認するまで実行しません。回数は初回を含みます。他のタスクは続行し、フォームは30分で期限切れです。", "No se ejecuta hasta confirmar. El total incluye la primera ejecucion. Las otras tareas siguen. El formulario vence en 30 minutos."),
	qPrompt:              relayWords("Task content", "任务内容", "工作內容", "タスク内容", "Contenido de la tarea"),
	qCreateState:         relayWords("After admission", "入队后状态", "加入佇列後狀態", "追加後の状態", "Estado al agregar"),
	qAlreadyAdded:        relayWords("Already queued; this submission will not add another task", "该任务已入队，本次提交不会重复添加", "此工作已加入佇列，本次送出不會重複新增", "追加済みです。重複して追加しません", "Ya se agrego; este envio no crea otra tarea"),
	qDraftLimit:          relayWords("Too many recent task forms. Wait for old forms to expire.", "近期任务表单过多，请等待旧表单失效后再添加。", "近期工作表單過多，請等待舊表單失效後再新增。", "最近のフォームが多すぎます。古いフォームの期限切れを待ってください。", "Demasiados formularios recientes. Espera a que caduquen."),
	qSaveHeld:            relayWords("Save & keep editing", "保存并继续编辑", "儲存並繼續編輯", "保存して編集を継続", "Guardar y seguir editando"),
	qTitle:               relayWords("Session queue", "任务队列", "工作佇列", "タスクキュー", "Cola de tareas"),
	qAdded:               relayWords("Queued · #%d", "已排队 · 第 %d 位", "已排隊 · 第 %d 位", "待機中 · %d 番", "En cola · nº %d"),
	qStale:               relayWords("Queue changed. Open /queue again.", "队列已变化，请重新打开 /queue。", "佇列已變更，請重新開啟 /queue。", "キューが変わりました。/queue を開き直してください。", "La cola cambió. Abre /queue de nuevo."),
	qWriteError:          relayWords("Queue save failed. Check /queue before retrying.", "保存失败，请先用 /queue 核对再重试。", "儲存失敗，請先用 /queue 核對再重試。", "保存失敗。再試行の前に /queue を確認してください。", "No se pudo guardar. Comprueba /queue antes de reintentar."),
	qUnavailable:         relayWords("Queue controls unavailable", "队列操作不可用", "佇列操作無法使用", "キュー操作を利用できません", "Controles no disponibles"),
	qUnknown:             relayWords("Outcome unknown. Paused. Check history before retrying.", "结果不明，已暂停。重试前请核对历史。", "結果不明，已暫停。重試前請核對歷史。", "結果不明で停止中。再試行前に履歴を確認してください。", "Resultado desconocido. En pausa. Revisa el historial."),
	qInvalid:             relayWords("Check position, time, or count (1–999).", "请核对位置、时间或次数（1 至 999）。", "請核對位置、時間或次數（1 至 999）。", "位置・時刻・回数（1〜999）を確認してください。", "Revisa posición, hora o repeticiones (1 a 999)."),
	qInvalidTime:         relayWords("Choose a valid time in the future. The schedule was not changed.", "请选择晚于当前时间的有效日期和时间，原定时设置未更改。", "請選擇晚於目前時間的有效日期和時間，原排程未變更。", "現在より後の有効な日時を選んでください。予約は変更されていません。", "Elige una fecha y hora futuras válidas. No se cambió la programación."),
	qTextOnly:            relayWords("Only unedited, pending tasks can be sent; tasks without attachments still need text.", "仅支持未在编辑的排队任务；无附件的任务仍需填写文字。", "僅支援未在編輯的排隊工作；無附件的仍需要文字。", "編集中でない待機タスクのみ対応。添付なしはテキストが必要です。", "Solo tareas pendientes fuera de edición; sin adjuntos aún requieren texto."),
	qClearWarn:           relayWords("Remove all your queued tasks and remaining repeats here? The running turn continues.", "清空本会话中你的任务和剩余次数？正在运行的这一轮不会中断。", "清空此對話中你的工作和剩餘次數？執行中的回合不會中斷。", "自分の待機分と残りの反復を削除しますか？実行中の処理は続きます。", "¿Eliminar tus tareas pendientes y repeticiones? La actual continúa."),
	qDeleteWarn:          relayWords("Cancel this task and all remaining runs? A started run will finish.", "取消这项任务和全部剩余次数？已开始的一轮会继续。", "取消這項工作和全部剩餘次數？已開始的回合會繼續。", "このタスクの残りを削除しますか？実行中の処理は続きます。", "¿Eliminar todas las repeticiones pendientes? La actual continúa."),
	qRetryWarn:           relayWords("This may repeat work. Confirm you checked the prior attempt and want to retry.", "可能重复执行。已核对上次记录，确认重新执行？", "可能重複執行。已核對上次記錄，確認重新執行？", "重複の可能性があります。履歴を確認して再試行しますか？", "Puede duplicarse. ¿Revisaste el historial y quieres reintentar?"),
	qSteerWarn:           relayWords("Send once to the current turn via /ps and cancel remaining runs on success?", "通过 /ps 向当前任务追加一次，成功后取消全部剩余次数？", "透過 /ps 向目前工作追加一次，成功後取消全部剩餘次數？", "/ps で今回だけ送信し、成功後に残りを取り消しますか？", "¿Enviar una vez con /ps y cancelar las repeticiones si tiene éxito?"),
	qSaved:               relayWords("Queue updated", "队列已更新", "佇列已更新", "更新済み", "Cola actualizada"),
	qRemoved:             relayWords("Removed from queue", "已移出队列", "已移出佇列", "削除済み", "Eliminada"),
	qSearch:              relayWords("Search full prompts", "搜索完整提示词", "搜尋完整提示詞", "全文検索", "Buscar texto"),
	qDelete:              relayWords("Delete", "删除", "刪除", "削除", "Eliminar"),
	qEdit:                relayWords("Edit prompt", "编辑提示词", "編輯提示詞", "編集", "Editar texto"),
	qTime:                relayWords("Schedule", "定时", "定時", "予約", "Programar"),
	qCount:               relayWords("Runs", "执行次数", "執行次數", "回数", "Ejecuciones"),
	qPS:                  relayWords("Send as /ps", "转为 /ps", "轉為 /ps", "/ps で送信", "Enviar con /ps"),
	qSending:             relayWords("Sending", "发送中", "傳送中", "送信中", "Enviando"),
	qStopping:            relayWords("Pauses after this run", "本轮后暂停", "本輪後暫停", "完了後に一時停止", "Pausa al terminar"),
	qRunning:             relayWords("Running", "执行中", "執行中", "実行中", "En curso"),
	qEditing:             relayWords("Editing · on hold", "编辑中，暂不执行", "編輯中，暫不執行", "編集中・保留", "En edición"),
	qPaused:              relayWords("Paused", "已暂停", "已暫停", "一時停止中", "En pausa"),
	qLater:               relayWords("Scheduled", "已定时", "已定時", "予約済み", "Programada"),
	qWaiting:             relayWords("Waiting", "等待执行", "等待執行", "待機中", "En espera"),
	qPick:                relayWords("Choose a task", "选择任务", "選擇工作", "タスクを選択", "Elegir tarea"),
	qEmpty:               relayWords("No matching tasks", "暂无匹配的任务", "暫無符合的工作", "該当なし", "Sin tareas"),
	qRefresh:             relayWords("Show all", "刷新全部", "重新整理全部", "すべて表示", "Ver todo"),
	qMedia:               relayWords("Attachments: %d", "附件：%d", "附件：%d", "添付：%d", "Adjuntos: %d"),
	qProgress:            relayWords("Runs: %d/%d · Failures: %d", "已执行 %d/%d 次 · 失败 %d 次", "已執行 %d/%d 次 · 失敗 %d 次", "実行 %d/%d · 失敗 %d", "Ejecuciones: %d/%d · Fallos: %d"),
	qInterval:            relayWords("Interval", "间隔", "間隔", "間隔", "Intervalo"),
	qResolve:             relayWords("Review retry", "核对后重试", "核對後重試", "再試行を確認", "Revisar reintento"),
	qFirst:               relayWords("First", "置顶", "置頂", "先頭", "Inicio"),
	qUp:                  relayWords("Up", "上移", "上移", "上へ", "Subir"),
	qDown:                relayWords("Down", "下移", "下移", "下へ", "Bajar"),
	qLast:                relayWords("Last", "置底", "置底", "末尾", "Final"),
	qMove:                relayWords("Move to…", "移动到指定位置", "移動到指定位置", "位置指定", "Mover a…"),
	qCancelRest:          relayWords("Cancel repeats", "取消剩余", "取消剩餘", "残りを削除", "Cancelar resto"),
	qResume:              relayWords("Resume", "恢复", "恢復", "再開", "Reanudar"),
	qPause:               relayWords("Pause", "暂停", "暫停", "一時停止", "Pausar"),
	qHoldAll:             relayWords("Pause all", "全部暂停", "全部暫停", "全停止", "Pausar todo"),
	qResumeAll:           relayWords("Resume all", "全部恢复", "全部恢復", "全再開", "Reanudar todo"),
	qClear:               relayWords("Clear", "清空", "清空", "全削除", "Vaciar"),
	qConfirm:             relayWords("Confirm", "确认", "確認", "確認", "Confirmar"),
	qBack:                relayWords("Cancel", "取消", "取消", "キャンセル", "Cancelar"),
	qSave:                relayWords("Save", "保存", "儲存", "保存", "Guardar"),
	qEditHint:            relayWords("On hold. Save this section before switching. Reopen after 15 min.", "编辑期间暂停。切换段落前请保存当前段，超过 15 分钟请重新打开。", "編輯中暫停。切換段落前請儲存，超過 15 分鐘請重新開啟。", "編集中は保留。切り替え前に保存し、15 分後は開き直してください。", "En espera. Guarda antes de cambiar de sección. Reabre tras 15 min."),
	qSegment:             relayWords("Section", "选择段落", "選擇段落", "セクション", "Sección"),
	qCountHint:           relayWords("Total 1–999 (already run: %d)", "总次数 1 至 999（已执行 %d 次）", "總次數 1 至 999（已執行 %d 次）", "合計 1〜999（実行済み %d）", "Total 1 a 999 (ya ejecutadas: %d)"),
	qIntervalHint:        relayWords("Time between runs: 0, 5m, 1h", "执行间隔：0 连续执行，或填 5m、1h", "執行間隔：0 連續執行，或填 5m、1h", "間隔：0 連続、5m、1h", "Intervalo: 0 continuo, 5m, 1h"),
	qFailure:             relayWords("On error", "发生错误时", "發生錯誤時", "エラー時", "Si falla"),
	qContinue:            relayWords("Continue", "继续执行", "繼續執行", "続行", "Continuar"),
	qDelay:               relayWords("Delay", "延迟执行", "延遲執行", "遅延", "Demora"),
	qIdle:                relayWords("Next available slot (clear schedule)", "空闲后执行（取消定时）", "空閒後執行（取消定時）", "空き次第（予約解除）", "Al quedar libre (quitar horario)"),
	qPickTime:            relayWords("Specific time (UTC+8) overrides delay", "指定北京时间（优先于延迟）", "指定北京時間（優先於延遲）", "時刻指定（UTC+8、優先）", "Hora (UTC+8) prioritaria"),
	qPosition:            relayWords("Position 1–%d or choose below", "指定第 1 至 %d 位，或在下方选任务", "指定第 1 至 %d 位，或在下方選工作", "1〜%d または下から選択", "Posición 1 a %d o elige abajo"),
	qTarget:              relayWords("Or choose a target", "或选择目标任务", "或選擇目標工作", "または対象を選択", "O elige destino"),
	qSide:                relayWords("Insert", "插入位置", "插入位置", "挿入", "Insertar"),
	qBefore:              relayWords("Before", "之前", "之前", "前", "Antes"),
	qAfter:               relayWords("After", "之后", "之後", "後", "Después"),
	qAttachLabel:         relayWords("Caption (optional)", "随附文字（可选）", "隨附文字（可選）", "添付テキスト（任意）", "Texto adjunto (opcional)"),
	qAttachHint:          relayWords("Enter text to send with the attachments. Leave empty to send attachments only.", "可输入随附件一起发送的文字；留空则只发送附件。", "可輸入隨附件一起傳送的文字；留空則只傳送附件。", "添付と一緒に送るテキストを入力。空欄なら添付のみ送信。", "Escribe el texto que acompaña a los adjuntos; vacío envía solo los adjuntos."),
	qAttachQueued:        relayWords("No text needed; this task runs in the queue even if left empty.", "无需填写文字也会排队执行。", "無需填寫文字也會排隊執行。", "空欄でもキューで実行されます。", "Sin texto también se ejecuta en cola."),
}
