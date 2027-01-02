package core

import (
	"strconv"
	"strings"
)

const (
	MsgNativeFormInvalid        MsgKey = "native_form_invalid"
	MsgNativeFormPending        MsgKey = "native_form_pending"
	MsgNativeFormTimeout        MsgKey = "native_form_timeout"
	MsgNativeFormChatUnverified MsgKey = "native_form_chat_unverified"
	MsgUpgradeCommandAligned    MsgKey = "upgrade_command_aligned"
)

var nativeFormMessages = map[MsgKey]map[Language]string{
	MsgUpgradeCommandAligned:    relayWords("The standalone command now uses the same published version as this service: %s.", "裸命令已通过原生更新器统一为当前后台的正式发布版本：%s。", "獨立命令已透過原生更新器統一為目前服務的正式版本：%s。", "単独コマンドをサービスと同じ公開版 %s に更新しました。", "El comando independiente usa la misma version publicada que el servicio: %s."),
	MsgNativeFormInvalid:        relayWords("Invalid form data. Reopen the form and try again.", "表单数据无效，请重新打开后再试。", "表單資料無效，請重新開啟後再試。", "フォームの値が無効です。開き直してください。", "Datos de formulario invalidos. Abre el formulario de nuevo."),
	MsgNativeFormPending:        relayWords("Processing; the result will appear here. Do not submit again.", "正在处理，结果会在此显示，请勿重复提交。", "正在處理，結果會在此顯示，請勿重複提交。", "処理中です。結果を待ち、再送しないでください。", "Procesando. Espera el resultado sin volver a enviar."),
	MsgNativeFormTimeout:        relayWords("No result was received for this form. Check task history or the saved draft before retrying; the action may already have been accepted.", "尚未收到此表单的处理结果。请先查看任务记录或已保存草稿，再决定是否重试；操作可能已经受理。", "尚未收到此表單的處理結果。請先查看工作記錄或草稿，再決定是否重試；操作可能已受理。", "結果を受信できませんでした。再試行の前に履歴や下書きを確認してください。受付済みの場合があります。", "No se recibio el resultado. Revisa el historial o borrador antes de reintentar; la accion puede estar aceptada."),
	MsgNativeFormChatUnverified: relayWords("Could not verify this chat with the platform. No action was submitted; retry the same card when the connection is available.", "暂时无法向平台核验当前聊天，未提交操作；连接恢复后可直接重试这张卡片。", "暫時無法向平台核驗目前聊天，未提交操作；連線恢復後可直接重試此卡片。", "チャットを確認できませんでした。操作は送信されていません。接続が復旧したら同じカードで再試行してください。", "No se pudo verificar el chat. No se envio la accion; reintenta la misma tarjeta cuando vuelva la conexion."),
}

// IsNativeFormCommand is shared by adapters and the engine. Form fields must
// never fall through to ordinary conversation, hooks or agent prompts.
func IsNativeFormCommand(command string) bool {
	if isQuotaFormCommand(command) {
		return true
	}
	if isHandoffPickerCommand(command) {
		return true
	}
	if command == "/queue" || strings.HasPrefix(command, "/queue ") {
		return true
	}
	switch command {
	case "/protect save", "/protect inherit", "/protect defaults", "/protect cancel-access",
		"/provider new submit", "/provider new cancel",
		"/project choose", "/project preview", "/project discard", "/project edit-item", "/project save-item",
		"/provider manage edit-select", "/provider manage edit-submit", "/provider manage sync-confirm",
		"/provider manage push-next", "/provider manage push-prev", "/provider manage push-preview",
		"/provider manage push-all", "/provider manage push-clear", "/provider manage push-back",
		"/provider manage push-confirm", "/provider manage push-page", "/provider manage push-node",
		"/provider manage delete-preview", "/provider manage delete-confirm", "/provider manage cancel",
		"/relay peer submit", "/relay peer cancel",
		"/upgrade auth submit", "/upgrade auth cancel",
		"/notify save", "/notify all", "/notify none", "/notify close",
		"/relay manage compose-submit", "/relay manage select-preview",
		"/relay manage steer-preview",
		"/relay manage share-preview", "/relay manage share-all", "/relay manage share-dir-preview",
		"/relay manage bulk-preview", "/relay manage bulk-next", "/relay manage bulk-previous", "/relay manage bulk-all", "/relay manage bulk-select-all", "/relay manage bulk-clear",
		"/relay manage select-refresh", "/relay manage select-previous",
		"/relay manage select-next", "/relay manage select-filter":
		return true
	default:
		args := strings.Fields(command)
		if len(args) == 6 && args[0] == "/relay" && args[1] == "manage" && args[2] == "review" && args[5] == "answer" {
			return validProviderSyncID(args[3]) && validProviderSyncID(args[4])
		}
		return isSharingReviewFormCommand(command)
	}
}

func isSharingReviewFormCommand(command string) bool {
	args := strings.Fields(command)
	if len(args) != 5 || args[0] != "/relay" || args[1] != "manage" || !validProviderSyncID(args[3]) {
		return false
	}
	version, err := strconv.Atoi(args[4])
	if err != nil || version < 1 {
		return false
	}
	switch args[2] {
	case "share-approve", "share-reject", "share-review-all", "share-review-clear":
		return true
	default:
		return false
	}
}
