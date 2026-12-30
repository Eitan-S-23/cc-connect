package core

const (
	MsgHandoffReady            MsgKey = "handoff_ready"
	MsgHandoffAcceptedState    MsgKey = "handoff_accepted_state"
	MsgHandoffWaitingState     MsgKey = "handoff_waiting_state"
	MsgHandoffExpiredState     MsgKey = "handoff_expired_state"
	MsgHandoffReceiptCounts    MsgKey = "handoff_receipt_counts"
	MsgRecoveryDeliveryUnknown MsgKey = "recovery_delivery_unknown"
)

var handoffReceiptMessages = map[MsgKey]map[Language]string{
	MsgRecoveryDeliveryUnknown: relayWords("Native history delivery could not be confirmed. The original thread and snapshot are retained; queued work is paused and nothing was resent. Send a new message in this same chat later to recheck, then explicitly resume the queue.", "暂时无法确认原生历史是否已收到交接上下文。原线程与快照均已保留，队列已暂停，未重复投递。稍后请在本聊天窗口发新消息重新核验，再明确恢复队列。", "暫時無法確認原生歷史是否已收到交接上下文。保留原執行緒及快照，暫停佇列，未重複投遞。稍後在本聊天發新訊息核驗，再明確恢復佇列。", "引き継ぎ履歴の受信を確認できません。同じIDと履歴を保持し、キューを停止しました。同じチャットで後から再確認し、キューを明示的に再開してください。", "No se confirmó la entrega del historial. Se conservan ID y contexto; la cola está pausada sin reenviar. Envíe luego un mensaje en este chat para verificar y reanude la cola explícitamente."),
	MsgHandoffReady: relayWords(
		"Received the handoff from %s and selected new session %s. Your next message in this same chat will carry the handed-off context. No model request has been made yet; no task was replayed automatically.",
		"已接收来自 %s 的交接，并切换到新会话 %s。下一条消息将在本聊天窗口携带交接上下文继续。尚未发起模型请求，也未自动重跑任务。",
		"已接收來自 %s 的交接，並切換至新會話 %s。下一則訊息會在本聊天視窗攜帶交接上下文繼續。尚未發起模型請求，也未自動重跑任務。",
		"%s から引き継ぎを受け取り、新しいセッション %s を選択しました。同じチャットの次のメッセージに履歴を添付します。モデルへの要求やタスクの自動再実行はまだ行っていません。",
		"Se recibió la transferencia de %s y se seleccionó la sesión nueva %s. El próximo mensaje en este chat incluirá el contexto. Aún no se hizo ninguna solicitud al modelo ni se repitió ninguna tarea automáticamente."),
	MsgHandoffAcceptedState: relayWords("Accepted; new session prepared", "已同意，新会话已准备", "已同意，新會話已準備", "承認済み・新規会話を準備", "Aceptada; sesión preparada"),
	MsgHandoffWaitingState:  relayWords("Invitation delivered; awaiting acceptance", "邀请已送达，等待同意", "邀請已送達，等待同意", "招待送信済み・承認待ち", "Invitación entregada; esperando aceptación"),
	MsgHandoffExpiredState:  relayWords("Invitation expired", "邀请已过期", "邀請已過期", "招待が期限切れ", "Invitación caducada"),
	MsgHandoffReceiptCounts: relayWords("Accepted: %d; awaiting acceptance: %d; expired: %d", "已同意：%d；等待同意：%d；已过期：%d", "已同意：%d；等待同意：%d；已過期：%d", "承認済み：%d、承認待ち：%d、期限切れ：%d", "Aceptadas: %d; pendientes: %d; caducadas: %d"),
}
