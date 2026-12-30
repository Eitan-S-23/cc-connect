package core

const (
	MsgQuotaTitle        MsgKey = "quota_title"
	MsgQuotaSettings     MsgKey = "quota_settings"
	MsgQuotaDescription  MsgKey = "quota_description"
	MsgQuotaShow         MsgKey = "quota_show"
	MsgQuotaAuto         MsgKey = "quota_auto"
	MsgQuotaInterval     MsgKey = "quota_interval"
	MsgQuotaSave         MsgKey = "quota_save"
	MsgQuotaCancel       MsgKey = "quota_cancel"
	MsgQuotaRefresh      MsgKey = "quota_refresh"
	MsgQuotaOn           MsgKey = "quota_on"
	MsgQuotaOff          MsgKey = "quota_off"
	MsgQuotaSaved        MsgKey = "quota_saved"
	MsgQuotaSaveFailed   MsgKey = "quota_save_failed"
	MsgQuotaInvalid      MsgKey = "quota_invalid"
	MsgQuotaStaleForm    MsgKey = "quota_stale_form"
	MsgQuotaUnsupported  MsgKey = "quota_unsupported"
	MsgQuotaUnavailable  MsgKey = "quota_unavailable"
	MsgQuotaNotQueried   MsgKey = "quota_not_queried"
	MsgQuotaUnknown      MsgKey = "quota_unknown"
	MsgQuotaUnlimited    MsgKey = "quota_unlimited"
	MsgQuotaRawUnit      MsgKey = "quota_raw_unit"
	MsgQuotaKeyScope     MsgKey = "quota_key_scope"
	MsgQuotaBalanceScope MsgKey = "quota_balance_scope"
	MsgQuotaRemaining    MsgKey = "quota_remaining"
	MsgQuotaUsed         MsgKey = "quota_used"
	MsgQuotaGranted      MsgKey = "quota_granted"
	MsgQuotaAccount      MsgKey = "quota_account"
	MsgQuotaObserved     MsgKey = "quota_observed"
	MsgQuotaExpires      MsgKey = "quota_expires"
	MsgQuotaFooter       MsgKey = "quota_footer"
	MsgQuotaKeyFooter    MsgKey = "quota_key_footer"
	MsgQuotaStale        MsgKey = "quota_stale"
	MsgQuotaUsage        MsgKey = "quota_usage"
)

var providerQuotaMessages = map[MsgKey]map[Language]string{
	MsgQuotaTitle:        relayWords("Provider Quota", "供应商额度", "供應商額度", "プロバイダー残高", "Cuota del proveedor"),
	MsgQuotaSettings:     relayWords("Quota Settings", "额度设置", "額度設定", "残高の設定", "Configurar cuota"),
	MsgQuotaDescription:  relayWords("Settings apply to this bot only. Footer display and automatic refresh are OFF by default. Automatic refresh runs only during work; manual refresh has a 10-second cooldown. Missing values are unknown, not zero.", "设置仅作用于当前机器人。富文本显示和自动刷新默认关闭；自动刷新仅在工作期间运行，手动刷新有 10 秒冷却。缺失值显示未知，不当作零。", "設定僅作用於目前機器人。富文字顯示及自動刷新預設關閉；自動刷新只在工作時執行，手動刷新有 10 秒冷卻。缺失值顯示未知，不當作零。", "このボットのみの設定です。表示と自動更新は初期状態で無効です。作業中のみ自動更新し、手動更新には10秒の間隔があります。不明な値はゼロではありません。", "Solo afecta a este bot. La visualización y actualización automática están desactivadas por defecto. Se actualiza durante el trabajo; la actualización manual tiene 10 segundos de espera. Los valores ausentes son desconocidos, no cero."),
	MsgQuotaShow:         relayWords("Show quota in rich footer", "富文本显示额度", "富文字顯示額度", "カード下部に残高を表示", "Mostrar cuota en la tarjeta"),
	MsgQuotaAuto:         relayWords("Automatically refresh quota", "自动刷新额度", "自動刷新額度", "残高を自動更新", "Actualizar cuota automáticamente"),
	MsgQuotaInterval:     relayWords("Refresh interval (seconds, 30-3600)", "刷新间隔（秒，30 至 3600）", "刷新間隔（秒，30 至 3600）", "更新間隔（秒、30〜3600）", "Intervalo (segundos, 30-3600)"),
	MsgQuotaSave:         relayWords("Save Settings", "保存设置", "儲存設定", "設定を保存", "Guardar ajustes"),
	MsgQuotaCancel:       relayWords("Cancel", "取消", "取消", "キャンセル", "Cancelar"),
	MsgQuotaRefresh:      relayWords("Refresh Quota", "刷新额度", "刷新額度", "残高を更新", "Actualizar cuota"),
	MsgQuotaOn:           relayWords("On", "开启", "開啟", "有効", "Activado"),
	MsgQuotaOff:          relayWords("Off", "关闭", "關閉", "無効", "Desactivado"),
	MsgQuotaSaved:        relayWords("Settings saved. Existing conversations, providers and retries are unchanged.", "设置已保存，未改变会话、供应商或重试任务。", "設定已儲存，未變更會話、供應商或重試工作。", "設定を保存しました。会話・プロバイダー・再試行は変更しません。", "Ajustes guardados. No se cambiaron las sesiones, proveedores ni reintentos."),
	MsgQuotaSaveFailed:   relayWords("Could not save quota settings; the previous setting remains active.", "额度设置保存失败，仍沿用原设置。", "額度設定儲存失敗，仍沿用原設定。", "設定を保存できません。以前の設定を維持します。", "No se guardaron los ajustes; se conserva la configuración anterior."),
	MsgQuotaInvalid:      relayWords("Choose On/Off and an interval of 30-3600 seconds. Enable footer display before automatic refresh.", "请选择开启或关闭，刷新间隔为 30 至 3600 秒；须先开启富文本显示，才能自动刷新。", "請選擇開啟或關閉，刷新間隔為 30 至 3600 秒；須先開啟富文字顯示，才能自動刷新。", "有効・無効と30〜3600秒の間隔を選択してください。自動更新には表示を有効にする必要があります。", "Elija Activado/Desactivado y un intervalo de 30-3600 segundos. Active la visualización antes de la actualización automática."),
	MsgQuotaStaleForm:    relayWords("This settings card is stale or belongs to another user/chat. Open /usage quota again; nothing changed.", "设置卡片已过期、设置已改变或不属于当前用户/聊天。请重新打开 /usage quota，未修改设置。", "設定卡片已過期、設定已變更或不屬於目前使用者／聊天。請重新開啟 /usage quota，未修改設定。", "設定カードが古いか、別の利用者・チャットのものです。/usage quota を開き直してください。", "La tarjeta caducó, cambió la configuración o pertenece a otro usuario/chat. Abra /usage quota; no se cambió nada."),
	MsgQuotaUnsupported:  relayWords("The current provider's quota interface is not verified/configured. No balance was assumed.", "当前供应商额度接口尚未验证或配置，未猜测余额。", "目前供應商額度介面尚未驗證或設定，未猜測餘額。", "現在のプロバイダーの残高APIは未確認・未設定です。残高は推測しません。", "La API de cuota del proveedor no está verificada/configurada. No se supuso ningún saldo."),
	MsgQuotaUnavailable:  relayWords("Quota query failed. The last successful value, if any, is retained and marked stale.", "额度查询失败；如有上次成功值则保留，并标记未更新。", "額度查詢失敗；保留上次成功值（如有），並標示未更新。", "残高の取得に失敗しました。前回の値があれば保持し、未更新と表示します。", "Falló la consulta. Se conserva el último valor válido, marcado sin actualizar."),
	MsgQuotaNotQueried:   relayWords("Quota: not queried; use /usage", "额度：未查询，可用 /usage 查询", "額度：未查詢，可用 /usage 查詢", "残高：未取得。/usage で取得", "Cuota: sin consultar; use /usage"),
	MsgQuotaUnknown:      relayWords("Unknown", "未知", "未知", "不明", "Desconocido"),
	MsgQuotaUnlimited:    relayWords("Unlimited", "无限额度", "無限額度", "無制限", "Ilimitada"),
	MsgQuotaRawUnit:      relayWords("quota units", "额度单位", "額度單位", "クォータ単位", "unidades de cuota"),
	MsgQuotaKeyScope:     relayWords("Key quota (not necessarily account balance)", "Key 额度（不一定是账户余额）", "Key 額度（不一定是帳戶餘額）", "キーのクォータ（口座残高とは限りません）", "Cuota de la clave (no necesariamente el saldo de la cuenta)"),
	MsgQuotaBalanceScope: relayWords("Provider-reported balance", "供应商返回的余额", "供應商回傳的餘額", "プロバイダーが報告した残高", "Saldo informado por el proveedor"),
	MsgQuotaRemaining:    relayWords("Remaining: %s", "剩余额度：%s", "剩餘額度：%s", "残り：%s", "Disponible: %s"),
	MsgQuotaUsed:         relayWords("Used: %s", "已使用：%s", "已使用：%s", "使用済み：%s", "Usada: %s"),
	MsgQuotaGranted:      relayWords("Total quota: %s", "总额度：%s", "總額度：%s", "合計：%s", "Cuota total: %s"),
	MsgQuotaAccount:      relayWords("Account balance explicitly allowed by the site: %s", "站点明确允许查询的账户余额：%s", "站點明確允許查詢的帳戶餘額：%s", "サイトが照会を許可した口座残高：%s", "Saldo de cuenta permitido por el sitio: %s"),
	MsgQuotaObserved:     relayWords("Last successful query: %s", "最近成功查询：%s", "最近成功查詢：%s", "最終取得：%s", "Última consulta válida: %s"),
	MsgQuotaExpires:      relayWords("Expires: %s", "到期时间：%s", "到期時間：%s", "有効期限：%s", "Caduca: %s"),
	MsgQuotaFooter:       relayWords("Balance: %s · Used: %s", "余额：%s · 已使用：%s", "餘額：%s · 已使用：%s", "残高：%s · 使用済み：%s", "Saldo: %s · Usada: %s"),
	MsgQuotaKeyFooter:    relayWords("Key remaining: %s · Used: %s", "Key 剩余额度：%s · 已使用：%s", "Key 剩餘額度：%s · 已使用：%s", "キー残量：%s · 使用済み：%s", "Clave disponible: %s · Usada: %s"),
	MsgQuotaStale:        relayWords("Not updated", "未更新", "未更新", "未更新", "Sin actualizar"),
	MsgQuotaUsage:        relayWords("/usage shows agent usage and provider quota; /usage refresh refreshes quota; /usage quota opens settings. Text controls: /usage quota show|auto on|off; /usage quota interval <seconds>.", "/usage 显示 Agent 用量及供应商额度；/usage refresh 刷新额度；/usage quota 打开设置。文字设置：/usage quota show|auto on|off；/usage quota interval <秒数>。", "/usage 顯示 Agent 用量及供應商額度；/usage refresh 刷新額度；/usage quota 開啟設定。文字設定：/usage quota show|auto on|off；/usage quota interval <秒數>。", "/usage で使用量と残高、/usage refresh で残高更新、/usage quota で設定します。show|auto on|off、interval <秒> も利用できます。", "/usage muestra uso y cuota; /usage refresh actualiza la cuota; /usage quota abre ajustes. Controles: show|auto on|off; interval <segundos>."),
}
