package core

const (
	MsgCleanContext          MsgKey = "clean-context"
	MsgContextTitle          MsgKey = "context_pause_title"
	MsgContextPaused         MsgKey = "context_paused"
	MsgContextOffer          MsgKey = "context_pause_offer"
	MsgContextCompress       MsgKey = "context_compress"
	MsgContextAnalyze        MsgKey = "context_analyze"
	MsgContextQueue          MsgKey = "context_view_queue"
	MsgContextKeepPaused     MsgKey = "context_keep_paused"
	MsgContextRepairedTitle  MsgKey = "context_repaired_title"
	MsgContextResumeChoice   MsgKey = "context_resume_choice"
	MsgContextContinue       MsgKey = "context_continue"
	MsgContextResumeQueue    MsgKey = "context_resume_queue"
	MsgContextStillPaused    MsgKey = "context_still_paused"
	MsgContextUnsupported    MsgKey = "context_cleanup_unsupported"
	MsgContextNoSession      MsgKey = "context_no_session"
	MsgContextStale          MsgKey = "context_cleanup_stale"
	MsgContextUsage          MsgKey = "context_cleanup_usage"
	MsgContextPlan           MsgKey = "context_cleanup_plan"
	MsgContextConfirm        MsgKey = "context_cleanup_confirm"
	MsgContextCleanFailed    MsgKey = "context_cleanup_failed"
	MsgContextCleanDone      MsgKey = "context_cleanup_done"
	MsgContextNoChanges      MsgKey = "context_cleanup_no_changes"
	MsgContextNeedsRepair    MsgKey = "context_needs_repair"
	MsgContextContinuePrompt MsgKey = "context_continue_prompt"
	MsgContextQueueResumed   MsgKey = "context_queue_resumed"
	MsgContextUnsafeResume   MsgKey = "context_unsafe_resume"
	MsgContextAnalysisFailed MsgKey = "context_analysis_failed"
)

var contextMaintenanceMessages = map[MsgKey]map[Language]string{
	MsgCleanContext: {
		LangEnglish:            "Analyze and safely clean native context; keep the original thread",
		LangChinese:            "分析并安全清理原生上下文，保留原会话",
		LangTraditionalChinese: "分析並安全清理原生上下文，保留原會話",
		LangJapanese:           "元のセッションを保ち、履歴を分析して安全に整理",
		LangSpanish:            "Analizar y limpiar el contexto nativo conservando la sesión",
	},
	MsgContextTitle: {
		LangEnglish:            "Context Full: Paused",
		LangChinese:            "上下文已满：会话已暂停",
		LangTraditionalChinese: "上下文已滿：會話已暫停",
		LangJapanese:           "コンテキスト上限：一時停止中",
		LangSpanish:            "Contexto lleno: en pausa",
	},
	MsgContextPaused: {
		LangEnglish:            "This original conversation is paused for context repair. Messages remain queued; /ps and automatic wakes cannot reach the agent. Use /compress or /clean-context, then explicitly choose how to resume.",
		LangChinese:            "原会话因上下文耗尽而暂停。消息会保留在队列中，转 PS、自动重试和自动唤醒不会发送给 Agent。请用 /compress 或 /clean-context 修复，再明确选择如何恢复。",
		LangTraditionalChinese: "原會話因上下文耗盡而暫停。訊息保留在佇列中，轉 PS、自動重試及喚醒不會送給 Agent。請用 /compress 或 /clean-context 修復，再選擇如何恢復。",
		LangJapanese:           "元の会話はコンテキスト修復待ちです。メッセージはキューに保持され、/ps、自動再試行、通知による再開は停止します。/compress または /clean-context で修復後、再開方法を選択してください。",
		LangSpanish:            "La conversación original está en pausa para reparar el contexto. Los mensajes quedan en cola; /ps, reintentos y reactivaciones automáticas no llegan al agente. Repare con /compress o /clean-context y elija cómo continuar.",
	},
	MsgContextOffer: {
		LangEnglish:            "Thread %s is retained. Pending messages: %d; pending child results: %d. No history was deleted, no new thread was created, and the failed request will not be replayed automatically.",
		LangChinese:            "保留原线程 %s。待处理消息：%d；待接收子任务结果：%d。未删除历史、未新建会话，也不会自动重放失败请求。",
		LangTraditionalChinese: "保留原執行緒 %s。待處理訊息：%d；待接收子任務結果：%d。未刪除歷史、未建立新會話，也不會自動重放失敗請求。",
		LangJapanese:           "元のスレッド %s を保持しています。待機メッセージ：%d、子タスクの結果：%d。履歴の削除、新規セッション作成、失敗した要求の自動再送は行いません。",
		LangSpanish:            "Se conserva la sesión %s. Mensajes pendientes: %d; resultados de subtareas: %d. No se borró historial, no se creó otra sesión ni se repetirá automáticamente la petición fallida.",
	},
	MsgContextCompress:      {LangEnglish: "Compress Current Session", LangChinese: "压缩当前会话", LangTraditionalChinese: "壓縮目前會話", LangJapanese: "現在の会話を圧縮", LangSpanish: "Comprimir sesión actual"},
	MsgContextAnalyze:       {LangEnglish: "Analyze and Clean Context", LangChinese: "分析并清理上下文", LangTraditionalChinese: "分析並清理上下文", LangJapanese: "履歴を分析して整理", LangSpanish: "Analizar y limpiar contexto"},
	MsgContextQueue:         {LangEnglish: "View Queue", LangChinese: "查看队列", LangTraditionalChinese: "查看佇列", LangJapanese: "キューを表示", LangSpanish: "Ver cola"},
	MsgContextKeepPaused:    {LangEnglish: "Keep Paused", LangChinese: "保持暂停", LangTraditionalChinese: "保持暫停", LangJapanese: "停止を維持", LangSpanish: "Mantener en pausa"},
	MsgContextRepairedTitle: {LangEnglish: "Context Maintenance", LangChinese: "上下文维护", LangTraditionalChinese: "上下文維護", LangJapanese: "コンテキスト保守", LangSpanish: "Mantenimiento del contexto"},
	MsgContextResumeChoice: {
		LangEnglish:            "The queue is still paused. Continue sends only a continuation request in this same chat and original thread; Resume Queue releases queued work sequentially. Neither choice replays the failed prompt.",
		LangChinese:            "队列仍暂停。“继续原任务”仅在当前聊天窗口、原线程发送一条续跑消息；“恢复队列”按顺序放行待处理消息。两者都不会重放失败请求。",
		LangTraditionalChinese: "佇列仍暫停。「繼續原任務」僅在目前聊天視窗、原執行緒送出一條續跑訊息；「恢復佇列」依序放行待處理訊息。都不會重放失敗請求。",
		LangJapanese:           "キューは停止したままです。「元の作業を続行」は同じチャットとスレッドに続行要求を1件送信します。「キューを再開」は待機要求を順番に処理します。失敗した要求は再送しません。",
		LangSpanish:            "La cola sigue en pausa. Continuar envía una sola petición en este chat y sesión; Reanudar cola libera el trabajo secuencialmente. Ninguna opción repite la petición fallida.",
	},
	MsgContextContinue:    {LangEnglish: "Continue Original Task", LangChinese: "继续原任务", LangTraditionalChinese: "繼續原任務", LangJapanese: "元の作業を続行", LangSpanish: "Continuar tarea original"},
	MsgContextResumeQueue: {LangEnglish: "Resume Queue", LangChinese: "恢复队列", LangTraditionalChinese: "恢復佇列", LangJapanese: "キューを再開", LangSpanish: "Reanudar cola"},
	MsgContextStillPaused: {LangEnglish: "The continuation completed. Previously queued messages and child results remain paused until you choose Resume Queue.", LangChinese: "本次续跑已完成。之前排队的消息和子任务结果仍暂停，直到你选择“恢复队列”。", LangTraditionalChinese: "本次續跑已完成。之前排隊的訊息及子任務結果仍暫停，直到你選擇「恢復佇列」。", LangJapanese: "続行要求が完了しました。待機メッセージと子タスクの結果は「キューを再開」を選ぶまで保持されます。", LangSpanish: "La continuación terminó. Los mensajes y resultados de subtareas siguen en pausa hasta que elija Reanudar cola."},
	MsgContextUnsupported: {LangEnglish: "This agent cannot safely clean native history. Native /compress may still be available.", LangChinese: "当前 Agent 不支持安全清理原生历史；仍可尝试其原生 /compress。", LangTraditionalChinese: "目前 Agent 不支援安全清理原生歷史；仍可嘗試原生 /compress。", LangJapanese: "このエージェントは履歴の安全な整理に対応していません。ネイティブ /compress が利用できる場合があります。", LangSpanish: "Este agente no permite limpiar el historial nativo de forma segura. Puede disponer de /compress nativo."},
	MsgContextNoSession:   {LangEnglish: "There is no saved native thread to maintain. No new conversation was created.", LangChinese: "没有已保存的原生线程可维护，未新建会话。", LangTraditionalChinese: "沒有已儲存的原生執行緒可維護，未建立新會話。", LangJapanese: "保守対象の保存済みスレッドがありません。新規会話は作成していません。", LangSpanish: "No hay una sesión nativa guardada para mantener. No se creó otra conversación."},
	MsgContextStale:       {LangEnglish: "This preview is stale or belongs to another user/conversation. Run /clean-context again; no history was changed.", LangChinese: "此预览已过期，或不属于当前用户/会话。请重新发送 /clean-context，未修改历史。", LangTraditionalChinese: "此預覽已過期，或不屬於目前使用者／會話。請重新送出 /clean-context，未修改歷史。", LangJapanese: "プレビューが古いか、別の利用者・会話のものです。/clean-context を再実行してください。履歴は変更していません。", LangSpanish: "La vista previa caducó o pertenece a otro usuario o conversación. Ejecute /clean-context otra vez; el historial no cambió."},
	MsgContextUsage:       {LangEnglish: "Use /clean-context to analyze, then its confirmation button to apply the preview. After a context repair: /clean-context continue or /clean-context resume. /compress preserves the saved original thread.", LangChinese: "用 /clean-context 先分析，再点击确认按钮应用预览。上下文修复后可用 /clean-context continue 或 /clean-context resume。/compress 保留已保存的原线程。", LangTraditionalChinese: "使用 /clean-context 先分析，再按確認按鈕套用預覽。修復後可用 /clean-context continue 或 /clean-context resume。/compress 保留已儲存的原執行緒。", LangJapanese: "/clean-context で分析後、確認ボタンで適用してください。修復後は /clean-context continue または /clean-context resume。/compress は保存済みの元スレッドを維持します。", LangSpanish: "Analice con /clean-context y aplique la vista previa mediante su botón de confirmación. Tras reparar: /clean-context continue o /clean-context resume. /compress conserva la sesión original."},
	MsgContextPlan: {
		LangEnglish:            "Read-only preview for thread %s: %d duplicate snapshots, %d confirmed failure records, %d native user messages. Visible text: %d -> %d bytes. Preserve the first snapshot, all user requirements, valid results, tool relationships, IDs and byte offsets. Confirmation rechecks the history revision and creates a backup before any change; file size does not shrink because offsets are padded.",
		LangChinese:            "线程 %s 的只读预览：%d 份重复快照、%d 条已确认的无用错误记录、%d 条原生用户消息。可见文本：%d -> %d 字节。保留首份快照、全部用户要求、有效结果、工具关联、ID 和字节偏移。确认时重新检查历史版本，先备份再修改；因填充保留偏移，文件体积不会缩小。",
		LangTraditionalChinese: "執行緒 %s 的唯讀預覽：%d 份重複快照、%d 條已確認的無用錯誤記錄、%d 條原生使用者訊息。可見文字：%d -> %d 位元組。保留首份快照、全部使用者要求、有效結果、工具關聯、ID 及位元組偏移。確認時重查版本，先備份再修改；填充保留偏移，因此檔案大小不變。",
		LangJapanese:           "スレッド %s の読み取り専用プレビュー：重複スナップショット %d、確認済みの不要なエラー %d、ユーザーメッセージ %d。可視テキスト：%d -> %d バイト。最初のスナップショット、要求、有効な結果、ツール関係、ID、バイト位置は保持します。確認時に版を再検証し、バックアップ後に変更します。位置保持の空白によりファイルサイズは変わりません。",
		LangSpanish:            "Vista previa de solo lectura de %s: %d instantáneas duplicadas, %d fallos confirmados y %d mensajes de usuario. Texto visible: %d -> %d bytes. Se conserva la primera instantánea, requisitos, resultados válidos, relaciones de herramientas, IDs y posiciones. La confirmación verifica la revisión y crea una copia antes de modificar; el archivo mantiene su tamaño mediante relleno.",
	},
	MsgContextConfirm:        {LangEnglish: "Confirm Safe Cleanup", LangChinese: "确认安全清理", LangTraditionalChinese: "確認安全清理", LangJapanese: "安全な整理を確認", LangSpanish: "Confirmar limpieza segura"},
	MsgContextCleanFailed:    {LangEnglish: "Context cleanup/resume failed: %s. The original thread is retained; queued work remains paused if blocked.", LangChinese: "上下文清理/恢复失败：%s。保留原线程，已暂停的待处理工作不会放行。", LangTraditionalChinese: "上下文清理／恢復失敗：%s。保留原執行緒，已暫停的工作不會放行。", LangJapanese: "履歴の整理・再開に失敗しました：%s。元のスレッドを保持し、停止中の要求は送信しません。", LangSpanish: "Falló la limpieza o reanudación: %s. Se conserva la sesión original; el trabajo bloqueado sigue en pausa."},
	MsgContextCleanDone:      {LangEnglish: "Removed %d duplicate snapshots and %d confirmed failure records, saving %d visible-text bytes. Original thread: %s. Backup: %s. No continuation was sent.", LangChinese: "清理 %d 份重复快照和 %d 条已确认错误记录，减少 %d 字节可见文本。原线程：%s。备份：%s。未自动发送续跑消息。", LangTraditionalChinese: "清理 %d 份重複快照及 %d 條已確認錯誤記錄，減少 %d 位元組可見文字。原執行緒：%s。備份：%s。未自動送出續跑訊息。", LangJapanese: "重複スナップショット %d 件と確認済みエラー %d 件を整理し、可視テキストを %d バイト削減しました。元スレッド：%s。バックアップ：%s。続行要求は送信していません。", LangSpanish: "Se limpiaron %d instantáneas y %d fallos confirmados, ahorrando %d bytes de texto visible. Sesión original: %s. Copia: %s. No se envió ninguna continuación."},
	MsgContextNoChanges:      {LangEnglish: "No safe cleanup candidates were found. Unclassified error text and all genuine requests remain intact. Use /compress for native summarization.", LangChinese: "未发现可安全清理的内容。无法确认来源的错误文本和所有真实请求均保留；可用 /compress 原生压缩。", LangTraditionalChinese: "未找到可安全清理的內容。來源未確認的錯誤文字及所有真實請求均保留；可用 /compress 原生壓縮。", LangJapanese: "安全に整理できる候補がありません。未分類のエラーと実際の要求は保持します。/compress で要約できます。", LangSpanish: "No hay candidatos seguros. Los errores sin clasificar y las peticiones reales se conservan. Use /compress para resumir."},
	MsgContextNeedsRepair:    {LangEnglish: "Repair the paused original thread successfully with /compress or confirmed /clean-context first. The queue has not been resumed.", LangChinese: "请先用 /compress 或确认后的 /clean-context 成功修复原线程，队列尚未恢复。", LangTraditionalChinese: "請先用 /compress 或確認後的 /clean-context 成功修復原執行緒，佇列尚未恢復。", LangJapanese: "先に /compress または確認済み /clean-context で元のスレッドを修復してください。キューは再開していません。", LangSpanish: "Repare primero la sesión original con /compress o /clean-context confirmado. La cola no se ha reanudado."},
	MsgContextContinuePrompt: {LangEnglish: "Please continue the previous work. Do not replay failed historical requests or old tool calls automatically; use the preserved context and current authorization.", LangChinese: "请继续之前的工作。不要自动重放历史失败请求或旧工具调用，沿用保留的上下文和当前授权。", LangTraditionalChinese: "請繼續之前的工作。不要自動重放歷史失敗請求或舊工具呼叫，沿用保留的上下文及目前授權。", LangJapanese: "前の作業を続けてください。過去の失敗した要求やツール呼び出しを自動再送せず、保持された履歴と現在の権限を使用してください。", LangSpanish: "Continúe el trabajo anterior. No repita automáticamente peticiones fallidas ni llamadas antiguas; utilice el contexto conservado y la autorización actual."},
	MsgContextQueueResumed:   {LangEnglish: "The original conversation's queue is resumed sequentially in its original chats. A new context-exhaustion error will pause it again. Explicit user pauses remain unchanged.", LangChinese: "已恢复原会话队列，消息仍在各自原聊天窗口按顺序处理；再次耗尽上下文会立即暂停。用户手动暂停的条目保持不变。", LangTraditionalChinese: "已恢復原會話佇列，訊息仍在各自原聊天視窗依序處理；再次耗盡上下文會立即暫停。使用者手動暫停的項目不變。", LangJapanese: "元の会話のキューを各メッセージの元チャットで順番に再開します。再度上限に達すると停止します。手動停止した項目は変更しません。", LangSpanish: "La cola original se reanuda secuencialmente en sus chats originales. Otro agotamiento la pausará de nuevo. Se conservan las pausas manuales."},
	MsgContextUnsafeResume:   {LangEnglish: "The saved original thread could not be safely resumed for maintenance. Its ID, history and queue are retained; no work prompt or new-thread fallback was sent.", LangChinese: "无法安全续接已保存的原线程进行维护。保留 ID、历史和队列，未发送工作提示，也未回退到新会话。", LangTraditionalChinese: "無法安全續接已儲存的原執行緒進行維護。保留 ID、歷史及佇列，未送出工作提示，也未回退至新會話。", LangJapanese: "元の保存済みスレッドを安全に再開できませんでした。ID、履歴、キューを保持し、作業要求や新規会話への切り替えは行っていません。", LangSpanish: "No se pudo reanudar la sesión guardada de forma segura. Se conservan ID, historial y cola; no se envió trabajo ni se creó otra sesión."},
	MsgContextAnalysisFailed: {LangEnglish: "Read-only context analysis failed: %s. No history was changed.", LangChinese: "上下文只读分析失败：%s。未修改历史。", LangTraditionalChinese: "上下文唯讀分析失敗：%s。未修改歷史。", LangJapanese: "読み取り専用の履歴分析に失敗しました：%s。履歴は変更していません。", LangSpanish: "Falló el análisis de solo lectura: %s. El historial no cambió."},
}
