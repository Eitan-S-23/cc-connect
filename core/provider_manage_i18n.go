package core

const (
	MsgProviderManageButton                  MsgKey = "provider_manage_button"
	MsgProviderManageEditButton              MsgKey = "provider_manage_edit_button"
	MsgProviderManageDeleteButton            MsgKey = "provider_manage_delete_button"
	MsgProviderManageBackButton              MsgKey = "provider_manage_back_button"
	MsgProviderManageMenuTitle               MsgKey = "provider_manage_menu_title"
	MsgProviderManageMenuHint                MsgKey = "provider_manage_menu_hint"
	MsgProviderManageMenuSummary             MsgKey = "provider_manage_menu_summary"
	MsgProviderManageUnsupported             MsgKey = "provider_manage_unsupported"
	MsgProviderManageUnavailable             MsgKey = "provider_manage_unavailable"
	MsgProviderManageEmpty                   MsgKey = "provider_manage_empty"
	MsgProviderManageLoadFailed              MsgKey = "provider_manage_load_failed"
	MsgProviderManageExpired                 MsgKey = "provider_manage_expired"
	MsgProviderManageSaveFailed              MsgKey = "provider_manage_save_failed"
	MsgProviderManageStaleSnapshot           MsgKey = "provider_manage_stale_snapshot"
	MsgProviderManageUnsupportedOverride     MsgKey = "provider_manage_unsupported_override"
	MsgProviderManageEditActiveWarn          MsgKey = "provider_manage_edit_active_warn"
	MsgProviderManageEditReconnectNotice     MsgKey = "provider_manage_edit_reconnect_notice"
	MsgProviderManageEditSelectTitle         MsgKey = "provider_manage_edit_select_title"
	MsgProviderManageEditSelectHint          MsgKey = "provider_manage_edit_select_hint"
	MsgProviderManageProviderLabel           MsgKey = "provider_manage_provider_label"
	MsgProviderManageProviderPlaceholder     MsgKey = "provider_manage_provider_placeholder"
	MsgProviderManageProviderRequired        MsgKey = "provider_manage_provider_required"
	MsgProviderManageContinueButton          MsgKey = "provider_manage_continue_button"
	MsgProviderManageEditFormTitle           MsgKey = "provider_manage_edit_form_title"
	MsgProviderManageEditFormHint            MsgKey = "provider_manage_edit_form_hint"
	MsgProviderManageEditSharedScope         MsgKey = "provider_manage_edit_shared_scope"
	MsgProviderManageEditSharedOthers        MsgKey = "provider_manage_edit_shared_others"
	MsgProviderManageEditKeyPlaceholder      MsgKey = "provider_manage_edit_key_placeholder"
	MsgProviderManageEditKeyStatusSet        MsgKey = "provider_manage_edit_key_status_set"
	MsgProviderManageEditKeyStatusUnset      MsgKey = "provider_manage_edit_key_status_unset"
	MsgProviderManageSaveButton              MsgKey = "provider_manage_save_button"
	MsgProviderManageCancelButton            MsgKey = "provider_manage_cancel_button"
	MsgProviderManageEditSaved               MsgKey = "provider_manage_edit_saved"
	MsgProviderManageEditKeyKept             MsgKey = "provider_manage_edit_key_kept"
	MsgProviderManageEditKeyUpdated          MsgKey = "provider_manage_edit_key_updated"
	MsgProviderManageEditOverrideNotice      MsgKey = "provider_manage_edit_override_notice"
	MsgProviderManageDeleteSelectTitle       MsgKey = "provider_manage_delete_select_title"
	MsgProviderManageDeleteSelectHint        MsgKey = "provider_manage_delete_select_hint"
	MsgProviderManageDeleteFieldLabel        MsgKey = "provider_manage_delete_field_label"
	MsgProviderManageDeleteFieldPlaceholder  MsgKey = "provider_manage_delete_field_placeholder"
	MsgProviderManageDeleteSelectionRequired MsgKey = "provider_manage_delete_selection_required"
	MsgProviderManagePreviewButton           MsgKey = "provider_manage_preview_button"
	MsgProviderManageDeleteConfirmTitle      MsgKey = "provider_manage_delete_confirm_title"
	MsgProviderManageDeleteConfirmSummary    MsgKey = "provider_manage_delete_confirm_summary"
	MsgProviderManageDeleteActiveWarn        MsgKey = "provider_manage_delete_active_warn"
	MsgProviderManageDeleteActiveClearWarn   MsgKey = "provider_manage_delete_active_clear_warn"
	MsgProviderManageDeleteSharedNote        MsgKey = "provider_manage_delete_shared_note"
	MsgProviderManageDeleteLocalNote         MsgKey = "provider_manage_delete_local_note"
	MsgProviderManageDeleteConfirmButton     MsgKey = "provider_manage_delete_confirm_button"
	MsgProviderManageDeleteDone              MsgKey = "provider_manage_delete_done"
	MsgProviderManageDeleteUnlinkedSummary   MsgKey = "provider_manage_delete_unlinked_summary"
	MsgProviderManageDeleteActiveSwitched    MsgKey = "provider_manage_delete_active_switched"
	MsgProviderManageDeleteActiveCleared     MsgKey = "provider_manage_delete_active_cleared"
	MsgProviderManageTagActive               MsgKey = "provider_manage_tag_active"
	MsgProviderManageTagShared               MsgKey = "provider_manage_tag_shared"
	MsgProviderManageTagLocal                MsgKey = "provider_manage_tag_local"
	MsgProviderManageTagOverride             MsgKey = "provider_manage_tag_override"
)

var providerManageMessages = map[MsgKey]map[Language]string{
	MsgProviderManageButton: relayWords(
		"Manage APIs",
		"管理已有 API",
		"管理已有 API",
		"API を管理",
		"Gestionar APIs",
	),
	MsgProviderManageEditButton: relayWords(
		"Edit URL / Key",
		"编辑 URL / Key",
		"編輯 URL / Key",
		"URL / Key を編集",
		"Editar URL / clave",
	),
	MsgProviderManageDeleteButton: relayWords(
		"Batch delete",
		"批量删除",
		"批次刪除",
		"一括削除",
		"Eliminar en lote",
	),
	MsgProviderManageBackButton: relayWords(
		"Back to providers",
		"返回 Provider 列表",
		"返回 Provider 清單",
		"プロバイダー一覧へ戻る",
		"Volver a proveedores",
	),
	MsgProviderManageMenuTitle: relayWords(
		"Manage Providers",
		"管理已有 API Provider",
		"管理已有 API Provider",
		"プロバイダー管理",
		"Gestionar proveedores",
	),
	MsgProviderManageMenuHint: relayWords(
		"Edit an existing provider's URL/API key or batch-delete providers for this project.",
		"可选择已有 API 修改 URL/Key，或按多选批量删除本项目的 Provider。",
		"可選擇已有 API 修改 URL/Key，或以多選批次刪除本專案的 Provider。",
		"既存プロバイダーの URL / API キー編集、または複数選択による一括削除を行います。",
		"Edita la URL/clave de un proveedor existente o elimina varios proveedores de este proyecto.",
	),
	MsgProviderManageMenuSummary: relayWords(
		"Configured providers: **%d** | Active: **%s**",
		"当前可用 Provider：**%d** 个 | 正在使用：**%s**",
		"目前可用 Provider：**%d** 個 | 正在使用：**%s**",
		"設定済みプロバイダー：**%d** 件 | 使用中：**%s**",
		"Proveedores configurados: **%d** | Activo: **%s**",
	),
	MsgProviderManageUnsupported: relayWords(
		"This platform does not support interactive provider management forms.",
		"当前平台不支持交互式 Provider 管理表单。",
		"目前平台不支援互動式 Provider 管理表單。",
		"このプラットフォームは対話型プロバイダー管理フォームに対応していません。",
		"Esta plataforma no admite formularios interactivos de gestión de proveedores.",
	),
	MsgProviderManageUnavailable: relayWords(
		"Provider management is not available for this project.",
		"当前项目暂不可用 Provider 管理功能。",
		"目前專案暫不可用 Provider 管理功能。",
		"このプロジェクトではプロバイダー管理を利用できません。",
		"La gestión de proveedores no está disponible para este proyecto.",
	),
	MsgProviderManageEmpty: relayWords(
		"No providers are configured for this project.",
		"当前项目暂无可管理的 Provider。",
		"目前專案暫無可管理的 Provider。",
		"このプロジェクトに設定されたプロバイダーはありません。",
		"No hay proveedores configurados para este proyecto.",
	),
	MsgProviderManageLoadFailed: relayWords(
		"Failed to load current providers. No changes were made.",
		"加载当前 Provider 列表失败，未作任何修改。",
		"載入目前 Provider 清單失敗，未作任何修改。",
		"プロバイダー一覧の読み込みに失敗しました。変更はありません。",
		"No se pudieron cargar los proveedores actuales. No se realizaron cambios.",
	),
	MsgProviderManageExpired: relayWords(
		"This management card has expired or is out of date. Please open /provider manage again.",
		"此管理卡片已过期或不是最新步骤，请重新打开 /provider manage。",
		"此管理卡片已過期或不是最新步驟，請重新開啟 /provider manage。",
		"この管理フォームは期限切れまたは最新ではありません。/provider manage を開き直してください。",
		"Este formulario de gestión caducó o está desactualizado. Vuelve a abrir /provider manage.",
	),
	MsgProviderManageSaveFailed: relayWords(
		"Failed to save provider changes. Original configuration and active sessions are unchanged.",
		"保存 Provider 修改失败，原配置与当前运行会话保持不变。",
		"儲存 Provider 修改失敗，原設定與目前執行會話維持不變。",
		"プロバイダー変更の保存に失敗しました。元の設定と実行中のセッションは変更されていません。",
		"No se pudieron guardar los cambios. La configuración original y las sesiones activas siguen intactas.",
	),
	MsgProviderManageStaleSnapshot: relayWords(
		"The provider configuration changed since this form was opened. Please open /provider manage again.",
		"打开表单后 Provider 配置已发生变化，请重新打开 /provider manage。",
		"開啟表單後 Provider 設定已發生變化，請重新開啟 /provider manage。",
		"フォームを開いた後にプロバイダー設定が変更されました。/provider manage を開き直してください。",
		"La configuración de proveedores cambió desde que abriste este formulario. Vuelve a abrir /provider manage.",
	),
	MsgProviderManageUnsupportedOverride: relayWords(
		"This provider uses custom environment or cloud overrides that cannot be safely updated here. Original configuration is unchanged.",
		"该 Provider 使用自定义环境变量或云端覆盖，无法通过此表单安全修改，原配置保持不变。",
		"此 Provider 使用自訂環境變數或雲端覆寫，無法透過此表單安全修改，原設定維持不變。",
		"このプロバイダーは独自の環境変数またはクラウド上書きを使用しているため、このフォームでは安全に更新できません。元の設定は変更されていません。",
		"Este proveedor usa anulaciones personalizadas de entorno o nube que no se pueden actualizar con seguridad aquí. La configuración original no cambió.",
	),
	MsgProviderManageEditActiveWarn: relayWords(
		"In use: saving will reconnect active sessions using this provider (history preserved); sessions using other providers are unaffected.",
		"当前使用中：保存后将重新连接正在使用该 Provider 的受影响会话（保留聊天历史），使用其他 Provider 的会话不受影响。",
		"目前使用中：儲存後將重新連線正在使用此 Provider 的受影響會話（保留聊天歷史），使用其他 Provider 的會話不受影響。",
		"現在使用中：保存するとこのプロバイダーを使用中のセッションは再接続されます（履歴は保持）。他のプロバイダーを使用するセッションには影響しません。",
		"En uso: al guardar se reconectarán las sesiones activas que usen este proveedor (se conserva el historial); las sesiones con otros proveedores no se verán afectadas.",
	),
	MsgProviderManageEditReconnectNotice: relayWords(
		"Active sessions using this provider will reconnect with the updated settings (history preserved).",
		"正在使用该 Provider 的受影响会话将按新配置重新连接（保留聊天历史）。",
		"正在使用此 Provider 的受影響會話將依新設定重新連線（保留聊天歷史）。",
		"このプロバイダーを使用中のセッションは新しい設定で再接続されます（履歴は保持）。",
		"Las sesiones activas que usen este proveedor se reconectarán con la nueva configuración (se conserva el historial).",
	),
	MsgProviderManageEditSelectTitle: relayWords(
		"Edit Provider",
		"选择要编辑的 Provider",
		"選擇要編輯的 Provider",
		"プロバイダーを編集",
		"Editar proveedor",
	),
	MsgProviderManageEditSelectHint: relayWords(
		"Select an existing provider to update its API URL or API key.",
		"从下拉选择器中选择一个已有 Provider，继续修改其 URL 或 API Key。",
		"從下拉選擇器中選擇一個已有 Provider，繼續修改其 URL 或 API Key。",
		"URL または API キーを更新する既存プロバイダーを選択してください。",
		"Selecciona un proveedor existente para actualizar su URL o clave API.",
	),
	MsgProviderManageProviderLabel: relayWords(
		"Provider",
		"Provider",
		"Provider",
		"プロバイダー",
		"Proveedor",
	),
	MsgProviderManageProviderPlaceholder: relayWords(
		"Choose a provider",
		"请选择一个 Provider",
		"請選擇一個 Provider",
		"プロバイダーを選択",
		"Elige un proveedor",
	),
	MsgProviderManageProviderRequired: relayWords(
		"Please select a valid provider.",
		"请选择一个有效的 Provider。",
		"請選擇一個有效的 Provider。",
		"有効なプロバイダーを選択してください。",
		"Selecciona un proveedor válido.",
	),
	MsgProviderManageContinueButton: relayWords(
		"Next",
		"下一步",
		"下一步",
		"次へ",
		"Siguiente",
	),
	MsgProviderManageEditFormTitle: relayWords(
		"Edit Provider: %s",
		"编辑 Provider：%s",
		"編輯 Provider：%s",
		"プロバイダー編集：%s",
		"Editar proveedor: %s",
	),
	MsgProviderManageEditFormHint: relayWords(
		"Update the API URL and optionally enter a new API key. Leave the API key blank to preserve the existing key (never echoed).",
		"可修改 API 地址；API Key 留空将保留原值（绝不回显原 Key），填写新值才会覆盖。",
		"可修改 API 位址；API Key 留空將保留原值（絕不回顯原 Key），填寫新值才會覆寫。",
		"API URL を更新し、必要に応じて新しい API キーを入力してください。空欄のままにすると現在のキーを保持します（既存のキーは表示されません）。",
		"Actualiza la URL de la API y, opcionalmente, introduce una nueva clave API. Déjala vacía para conservar la clave actual (nunca se muestra).",
	),
	MsgProviderManageEditSharedScope: relayWords(
		"Shared global provider: saving will create a project-local override for this project only. Global definitions and other projects will not be modified.",
		"该项来自全局共享 Provider：保存后仅为当前项目生成本地覆盖，不会修改全局定义或影响其他项目。",
		"此項來自全域共享 Provider：儲存後僅為目前專案產生本機覆寫，不會修改全域定義或影響其他專案。",
		"共有グローバルプロバイダー：保存するとこのプロジェクト専用のローカル上書きを作成します。グローバル定義や他プロジェクトは変更されません。",
		"Proveedor global compartido: al guardar se creará una anulación local solo para este proyecto. Las definiciones globales y otros proyectos no cambiarán.",
	),
	MsgProviderManageEditSharedOthers: relayWords(
		"Other projects also referencing this global provider: %s (unaffected).",
		"同时引用该全局 Provider 的其他项目：%s（不受影响）。",
		"同時引用此全域 Provider 的其他專案：%s（不受影響）。",
		"このグローバルプロバイダーを参照している他プロジェクト：%s（影響なし）。",
		"Otros proyectos que también referencian este proveedor global: %s (sin cambios).",
	),
	MsgProviderManageEditKeyPlaceholder: relayWords(
		"Leave blank to keep current key",
		"留空保留原 Key（输入新 Key 才会更新）",
		"留空保留原 Key（輸入新 Key 才會更新）",
		"空欄で現在のキーを保持",
		"Déjalo vacío para conservar la clave actual",
	),
	MsgProviderManageEditKeyStatusSet: relayWords(
		"Current API key: configured (hidden; leave blank to keep).",
		"当前 API Key：已配置（已隐藏，留空保留原值）。",
		"目前 API Key：已設定（已隱藏，留空保留原值）。",
		"現在の API キー：設定済み（非表示・空欄で保持）。",
		"Clave API actual: configurada (oculta; déjala vacía para conservarla).",
	),
	MsgProviderManageEditKeyStatusUnset: relayWords(
		"Current API key: not set (enter a key or leave blank).",
		"当前 API Key：未配置（可填写新 Key 或留空）。",
		"目前 API Key：未設定（可填寫新 Key 或留空）。",
		"現在の API キー：未設定（入力または空欄のまま）。",
		"Clave API actual: sin configurar (introduce una clave o déjala vacía).",
	),
	MsgProviderManageSaveButton: relayWords(
		"Save changes",
		"保存修改",
		"儲存修改",
		"変更を保存",
		"Guardar cambios",
	),
	MsgProviderManageCancelButton: relayWords(
		"Cancel",
		"取消",
		"取消",
		"キャンセル",
		"Cancelar",
	),
	MsgProviderManageEditSaved: relayWords(
		"Updated provider **%s**.",
		"已更新 Provider **%s**。",
		"已更新 Provider **%s**。",
		"プロバイダー **%s** を更新しました。",
		"Proveedor **%s** actualizado.",
	),
	MsgProviderManageEditKeyKept: relayWords(
		"Existing API key was preserved.",
		"原 API Key 已保留。",
		"原 API Key 已保留。",
		"既存の API キーを保持しました。",
		"Se conservó la clave API existente.",
	),
	MsgProviderManageEditKeyUpdated: relayWords(
		"API key was updated.",
		"API Key 已更新。",
		"API Key 已更新。",
		"API キーを更新しました。",
		"Se actualizó la clave API.",
	),
	MsgProviderManageEditOverrideNotice: relayWords(
		"Created a project-local override; global definition and other projects remain unchanged.",
		"已为本项目创建本地覆盖；全局 Provider 定义与其他项目保持不变。",
		"已為本專案建立本機覆寫；全域 Provider 定義與其他專案維持不變。",
		"プロジェクト専用のローカル上書きを作成しました。グローバル定義と他プロジェクトは変更されていません。",
		"Se creó una anulación local para este proyecto; la definición global y otros proyectos siguen intactos.",
	),
	MsgProviderManageDeleteSelectTitle: relayWords(
		"Batch Delete Providers",
		"批量删除 Provider",
		"批次刪除 Provider",
		"プロバイダーを一括削除",
		"Eliminar proveedores en lote",
	),
	MsgProviderManageDeleteSelectHint: relayWords(
		"Select one or more providers to remove from this project. You will preview the impact before confirming.",
		"多选一个或多个要从本项目移除的 Provider；下一步将预览删除影响，确认后才会执行。",
		"多選一個或多個要從本專案移除的 Provider；下一步將預覽刪除影響，確認後才會執行。",
		"このプロジェクトから削除するプロバイダーを 1 件以上選択してください。実行前に影響を確認できます。",
		"Selecciona uno o más proveedores para eliminar de este proyecto. Podrás revisar el impacto antes de confirmar.",
	),
	MsgProviderManageDeleteFieldLabel: relayWords(
		"Providers to delete",
		"选择要删除的 Provider",
		"選擇要刪除的 Provider",
		"削除するプロバイダー",
		"Proveedores a eliminar",
	),
	MsgProviderManageDeleteFieldPlaceholder: relayWords(
		"Select one or more providers",
		"可多选一个或多个 Provider",
		"可多選一個或多個 Provider",
		"1 件以上選択してください",
		"Selecciona uno o más proveedores",
	),
	MsgProviderManageDeleteSelectionRequired: relayWords(
		"Please select at least one valid provider to delete.",
		"请至少选择一个有效的 Provider。",
		"請至少選擇一個有效的 Provider。",
		"削除する有効なプロバイダーを 1 件以上選択してください。",
		"Selecciona al menos un proveedor válido para eliminar.",
	),
	MsgProviderManagePreviewButton: relayWords(
		"Preview deletion",
		"预览删除影响",
		"預覽刪除影響",
		"削除内容をプレビュー",
		"Previsualizar eliminación",
	),
	MsgProviderManageDeleteConfirmTitle: relayWords(
		"Confirm Batch Delete",
		"确认批量删除 Provider",
		"確認批次刪除 Provider",
		"一括削除の確認",
		"Confirmar eliminación en lote",
	),
	MsgProviderManageDeleteConfirmSummary: relayWords(
		"About to remove **%d** provider(s) from this project:",
		"即将从本项目移除 **%d** 个 Provider：",
		"即將從本專案移除 **%d** 個 Provider：",
		"このプロジェクトから **%d** 件のプロバイダーを削除します：",
		"Se eliminarán **%d** proveedor(es) de este proyecto:",
	),
	MsgProviderManageDeleteActiveWarn: relayWords(
		"Warning: **%s** is currently in use. After deletion, active selection will switch to **%s**, and affected sessions using the deleted provider(s) will reconnect (history preserved); sessions using other providers are unaffected.",
		"注意：**%s** 正在使用中。删除后将自动切换为 **%s**，正在使用已删 Provider 的受影响会话将重新连接（保留聊天历史）；使用其他 Provider 的会话不受影响。",
		"注意：**%s** 正在使用中。刪除後將自動切換為 **%s**，正在使用已刪 Provider 的受影響會話將重新連線（保留聊天歷史）；使用其他 Provider 的會話不受影響。",
		"警告：**%s** は現在使用中です。削除後は **%s** に切り替わり、削除対象を使用中のセッションは再接続されます（履歴は保持）。他のプロバイダーのセッションには影響しません。",
		"Aviso: **%s** está en uso. Tras eliminar, se cambiará a **%s** y las sesiones afectadas que usen el proveedor eliminado se reconectarán (se conserva el historial); las demás sesiones no se verán afectadas.",
	),
	MsgProviderManageDeleteActiveClearWarn: relayWords(
		"Warning: **%s** is currently in use and no providers will remain. Active selection will be cleared and affected active sessions will reconnect (history preserved).",
		"注意：**%s** 正在使用中且删除后将不再剩余任何 Provider。当前选中项将被清空，当前使用中的受影响会话将重新连接（保留聊天历史）。",
		"注意：**%s** 正在使用中且刪除後將不再剩餘任何 Provider。目前選取項將被清空，目前使用中的受影響會話將重新連線（保留聊天歷史）。",
		"警告：**%s** は現在使用中で、削除後にプロバイダーは残りません。使用中設定は解除され、使用中の受影響セッションは再接続されます（履歴は保持）。",
		"Aviso: **%s** está en uso y no quedarán proveedores. Se limpiará la selección activa y las sesiones activas afectadas se reconectarán (se conserva el historial).",
	),
	MsgProviderManageDeleteSharedNote: relayWords(
		"Shared global providers (%s) will only be unlinked from this project; global definitions and other projects will not be changed.",
		"全局共享项（%s）仅取消本项目引用，不会删除全局定义或影响其他项目。",
		"全域共享項（%s）僅取消本專案引用，不會刪除全域定義或影響其他專案。",
		"共有グローバルプロバイダー（%s）はこのプロジェクトからの参照解除のみ行います。グローバル定義と他プロジェクトは変更されません。",
		"Los proveedores globales compartidos (%s) solo se desvincularán de este proyecto; las definiciones globales y otros proyectos no cambiarán.",
	),
	MsgProviderManageDeleteLocalNote: relayWords(
		"Project-local providers (%s) will be removed from this project's configuration.",
		"本项目本地配置（%s）将从本项目配置中移除。",
		"本專案本機設定（%s）將從本專案設定中移除。",
		"プロジェクトローカル設定（%s）はこのプロジェクト設定から削除されます。",
		"Los proveedores locales del proyecto (%s) se eliminarán de la configuración de este proyecto.",
	),
	MsgProviderManageDeleteConfirmButton: relayWords(
		"Confirm delete",
		"确认删除",
		"確認刪除",
		"削除を確定",
		"Confirmar eliminación",
	),
	MsgProviderManageDeleteDone: relayWords(
		"Removed **%d** provider(s): %s.",
		"已移除 **%d** 个 Provider：%s。",
		"已移除 **%d** 個 Provider：%s。",
		"**%d** 件のプロバイダーを削除しました：%s。",
		"Se eliminaron **%d** proveedor(es): %s.",
	),
	MsgProviderManageDeleteUnlinkedSummary: relayWords(
		"Unlinked shared global refs (global & other projects unchanged): %s.",
		"已取消引用的全局共享项（全局及其他项目未受影响）：%s。",
		"已取消引用的全域共享項（全域及其他專案未受影響）：%s。",
		"参照解除した共有グローバル項目（グローバル・他プロジェクト変更なし）：%s。",
		"Referencias globales desvinculadas (global y otros proyectos sin cambios): %s.",
	),
	MsgProviderManageDeleteActiveSwitched: relayWords(
		"Active provider switched to **%s**.",
		"当前 Provider 已切换为 **%s**。",
		"目前 Provider 已切換為 **%s**。",
		"使用中のプロバイダーを **%s** に切り替えました。",
		"El proveedor activo cambió a **%s**.",
	),
	MsgProviderManageDeleteActiveCleared: relayWords(
		"No providers remain; active provider selection was cleared.",
		"已无剩余 Provider，当前选中项已清空。",
		"已無剩餘 Provider，目前選取項已清空。",
		"残りのプロバイダーがないため、使用中設定を解除しました。",
		"No quedan proveedores; se limpió la selección activa.",
	),
	MsgProviderManageTagActive: relayWords(
		"active",
		"当前使用",
		"目前使用",
		"使用中",
		"activo",
	),
	MsgProviderManageTagShared: relayWords(
		"shared",
		"全局共享",
		"全域共享",
		"共有",
		"compartido",
	),
	MsgProviderManageTagLocal: relayWords(
		"local",
		"本项目",
		"本專案",
		"ローカル",
		"local",
	),
	MsgProviderManageTagOverride: relayWords(
		"local override",
		"本地覆盖",
		"本機覆寫",
		"ローカル上書き",
		"anulación local",
	),
}
