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
	"provider_grant_in":                 relayWords("Inbound: %s → this instance", "接收：%s → 本机", "接收：%s → 本機", "受信：%s → このインスタンス", "Entrada: %s → esta instancia"),
	"provider_grant_out":                relayWords("Outbound: this instance → %s", "发送：本机 → %s", "傳送：本機 → %s", "送信：このインスタンス → %s", "Salida: esta instancia → %s"),
	"provider_grant_alias":              relayWords("Our name there: %s", "对端称本机为：%s", "對端稱本機為：%s", "接続先での名前：%s", "Nuestro nombre allí: %s"),
	"provider_grant_sender":             relayWords("the sending instance", "发送方实例", "傳送方實例", "送信元", "la instancia emisora"),
	"provider_grant_status":             relayWords("Edit: %s\nPush: %s", "匹配同步：%s\n批量推送：%s", "比對同步：%s\n批次推送：%s", "一致設定の同期：%s\n一括配信：%s", "Edición: %s\nEnvío: %s"),
	"provider_grant_allowed":            relayWords("allowed", "已授权", "已授權", "許可済み", "permitido"),
	"provider_grant_missing":            relayWords("not granted", "未授权", "未授權", "未許可", "sin permiso"),
	"provider_grant_scope":              relayWords("These buttons change incoming permissions only. Grants persist across restarts. Select targets for each sync.", "下方仅修改本机接收权限，重启后保留。每次同步仍需选择目标。", "下方僅修改本機接收權限，重啟後保留。每次同步仍需選擇目標。", "下の操作は受信許可のみ変更します。再起動後も有効です。同期ごとに対象を選択してください。", "Los botones solo cambian permisos de entrada, que se conservan tras reiniciar. Elige destinos en cada envío."),
	"provider_grant_offline":            relayWords("Offline; permissions not checked", "对端离线，权限未核实", "對端離線，權限未確認", "オフラインのため権限未確認", "Sin conexión; permisos sin comprobar"),
	"provider_grant_unknown":            relayWords("Could not verify permissions. Refresh to retry.", "暂时无法核实授权，请刷新重试。", "暫時無法確認授權，請重新整理。", "権限を確認できません。更新してください。", "Permisos sin comprobar. Actualiza para reintentar."),
	"provider_grant_old":                relayWords("Older peer; cannot check both permissions", "对端版本较旧，无法核实两项授权", "對端版本較舊，無法確認兩項授權", "接続先が古いため両方の権限を確認できません", "Versión anterior; no se pueden verificar ambos permisos"),
	"provider_sync_paused":              relayWords("Connection paused; permissions not checked", "连接已暂停，权限未核实", "連線已暫停，權限未確認", "接続一時停止中。権限未確認", "Conexión pausada; permisos sin comprobar"),
	"provider_grant_stale":              relayWords("Pairing or permissions changed. Reopen the instance.", "配对或授权已变更，请重新打开实例。", "配對或授權已變更，請重新開啟實例。", "接続または権限が変更されました。開き直してください。", "Cambió el enlace o el permiso. Vuelve a abrir la instancia."),
	"provider_sync_revoke":              relayWords("Revoke Provider sync", "撤销 Provider 同步", "撤銷 Provider 同步", "プロバイダー同期を取り消す", "Revocar sincronización de proveedores"),
	"provider_sync_revoke_help":         relayWords("Block edits of matching providers from this peer. Import and replacement permissions will not change.", "禁止对端修改本机匹配的 Provider，不影响批量导入及覆盖授权。", "禁止對端修改本機相符的 Provider，不影響批次匯入及覆蓋授權。", "一致する設定の編集を禁止します。一括取り込み権限は変更しません。", "Impide editar proveedores coincidentes sin cambiar permisos de importación o reemplazo."),
	"provider_push_permission_help":     relayWords("On %s open /relay → Collaboration settings → Instances → %s → Allow provider imports and replacement.", "请在 %s 打开 /relay → 协作设置 → 实例管理 → %s → 允许批量导入及覆盖。", "請在 %s 開啟 /relay → 協作設定 → 實例管理 → %s → 允許批次匯入及覆蓋。", "%s の /relay → 連携設定 → インスタンス管理 → %s で一括取り込みを許可してください。", "En %s abre /relay → Ajustes de colaboración → Instancias → %s → Permitir importación y reemplazo."),
	"provider_push_edit":                relayWords("Update selected matches", "修改选中的匹配项", "修改選取的相符項目", "選択対象を編集", "Editar coincidencias elegidas"),
	"provider_push_grant":               relayWords("Allow provider imports and replacement", "允许批量导入及覆盖 Provider", "允許批次匯入及覆寫 Provider", "プロバイダーの追加と置換を許可", "Permitir importar y sustituir proveedores"),
	"provider_push_revoke":              relayWords("Revoke provider imports and replacement", "撤销批量导入及覆盖权限", "撤銷批次匯入及覆寫權限", "プロバイダー置換権限を取り消す", "Revocar la importación y sustitución"),
	"provider_push_grant_help":          relayWords("Allow administrators of this peer to list projects by agent and add or replace entire provider lists including credentials. Replacement resets session bindings. Grant only to a trusted peer.", "允许此实例的管理员按 Agent 类型查看本机项目，添加或覆盖整份 Provider 列表（含凭据）。覆盖会重置会话绑定。请仅授权可信实例。", "允許此端管理員查看同類專案並新增或覆寫整份 Provider 清單（含憑證），覆寫會重設工作階段綁定。僅授權可信實例。", "相手の管理者に対象プロジェクトの一覧と認証情報を含む追加・全置換を許可します。置換で会話の紐付けが解除されます。", "Permite listar proyectos por agente, añadir o reemplazar proveedores con credenciales. Se reinician los enlaces de sesión al sustituir."),
	"provider_push_revoke_help":         relayWords("Prevent new imports and replacements from this peer.", "禁止该实例继续批量导入或覆盖。", "禁止此實例繼續批次匯入或覆寫。", "この相手からの追加と置換を禁止します。", "Bloquear importaciones y sustituciones de este par."),
	"provider_push_merge":               relayWords("Sync to other projects", "一键同步到其他项目", "一鍵同步到其他專案", "他のプロジェクトに同期", "Sincronizar con otros proyectos"),
	"provider_push_replace":             relayWords("Replace provider lists", "一键强制覆盖同步", "一鍵強制覆寫同步", "プロバイダーを全置換", "Reemplazar listas completas"),
	"provider_push_create":              relayWords("Add to multiple projects", "批量新建 Provider", "批次新增 Provider", "一括追加", "Añadir a varios proyectos"),
	"provider_push_instance":            relayWords("Same agent on this instance", "本实例全部同类型项目", "本實例全部同類專案", "このインスタンスの同種すべて", "Mismo agente en esta instancia"),
	"provider_push_all":                 relayWords("All same-agent projects", "所有实例同类型项目", "所有實例同類專案", "全インスタンスの同種すべて", "Mismo agente en todas las instancias"),
	"provider_push_pick":                relayWords("Choose projects", "自选目标项目", "自選目標專案", "プロジェクトを選択", "Elegir proyectos"),
	"provider_push_node":                relayWords("Select entire checked instances", "选中项所在实例全选", "勾選項所在實例全選", "選択先の同一インスタンスを全選択", "Seleccionar sus instancias completas"),
	"provider_push_clear":               relayWords("Clear all pages", "清空所有选择", "清空所有選擇", "すべて解除", "Borrar selección"),
	"provider_push_large":               relayWords("Bundle too large for paired sync. Use file import.", "超出配对传输大小限制，请改用文件导入。", "超出配對傳輸限制，請改用檔案匯入。", "容量超過。ファイルでインポートしてください。", "Paquete demasiado grande. Importa por archivo."),
	"provider_push_summary":             relayWords("%s · %s · %d providers · %d/%d destinations. Counts in parentheses are existing providers.", "%s · %s · %d 个 Provider，已选 %d/%d 个目标。括号内为原有数量。", "%s · %s · %d 個 Provider，已選 %d/%d 個目標。括號內為原有數量。", "%s · %s · %d 件 · 選択 %d/%d。括弧内は既存数。", "%s · %s · %d proveedores · %d/%d destinos. Entre paréntesis, los actuales."),
	"provider_push_warn":                relayWords("Replaces lists and references including credentials. Interrupts active work and clears session bindings. Missing active names switch to the first entry.", "将覆盖目标的完整列表、凭据和引用，中断运行中的任务并清除会话绑定。原选项不存在时切到首项。", "覆寫目標清單、憑證及引用，中斷工作並清除工作階段綁定。原選項不存在時使用首項。", "認証情報を含む全置換です。実行を中断し会話の紐付けを解除します。選択が消えれば先頭を使います。", "Sustituye listas, referencias y credenciales. Interrumpe tareas y desvincula sesiones. Si falta el activo usa el primero."),
	"provider_push_skip":                relayWords("Includes credentials. Skips duplicate names or credentials.", "包含凭据，跳过同名或同凭据的条目。", "包含憑證，跳過同名或同憑證項目。", "認証情報を含みます。名前・認証情報の重複は除外します。", "Incluye credenciales. Omite nombres o credenciales duplicados."),
	"provider_push_new":                 relayWords("Create %s here first, then add only this entry to the selected projects.", "先在本项目创建 %s，再只向所选项目新增这一项。", "先在本專案建立 %s，再向所選專案新增此項。", "ここで %s を作成し、選択先にこの項目だけを追加します。", "Crear %s aquí y añadir solo esta entrada a los destinos."),
	"provider_push_permissions":         relayWords("On the receiving peer use /relay → Collaboration settings → Instances → sender → Allow provider imports and replacement.", "请在接收端 /relay → 协作设置 → 实例管理 → 发送端 → 允许批量导入及覆盖 Provider。", "請在接收端 /relay → 協作設定 → 實例管理 → 傳送端允許批次匯入及覆寫。", "受信側の /relay で送信元の追加と置換を許可してください。", "En el receptor abre /relay y permite importar y sustituir para el remitente."),
	"provider_push_result":              relayWords("Written %d · skipped %d", "写入 %d · 跳过 %d", "寫入 %d · 跳過 %d", "書込 %d · 除外 %d", "Escritos %d · omitidos %d"),
	"provider_push_done":                relayWords("Processed %d/%d projects", "已处理 %d/%d 个项目", "已處理 %d/%d 個專案", "処理済み %d/%d 件", "Procesados %d/%d proyectos"),
	"provider_sync_scope":               relayWords("Apply changes to", "应用范围", "套用範圍", "適用範囲", "Aplicar cambios a"),
	"provider_sync_local":               relayWords("This project", "仅当前项目", "僅目前專案", "このプロジェクト", "Este proyecto"),
	"provider_sync_all":                 relayWords("Matching projects on all paired instances", "全部已配对实例的匹配项目", "全部已配對實例的相符專案", "全接続先の一致するプロジェクト", "Proyectos coincidentes de todas las instancias vinculadas"),
	"provider_sync_title":               relayWords("Provider sync", "同步 Provider", "同步 Provider", "プロバイダー同期", "Sincronizar proveedor"),
	"provider_sync_help":                relayWords("Optional sync matches BOTH the original URL and key across this instance and every paired instance. Names and models are preserved. Blank key keeps the existing key. Review matches before applying. Remote instances must explicitly allow Provider sync.", "可选同步会在当前实例及全部已配对实例中，匹配修改前 URL 和 Key 都相同的 Provider；名称和模型保留，Key 留空表示保留。先预览再确认，远端需明确开放 Provider 同步权限。", "可選同步會在本機及全部已配對實例中，匹配修改前 URL 和 Key 都相同的 Provider；保留名稱和模型，Key 留空表示保留。先預覽再確認，遠端需明確開放同步權限。", "元の URL とキーが両方一致する設定のみ同期します。名前とモデルは保持し、空欄のキーは変更しません。接続先の同期許可が必要です。", "Sincroniza solo si coinciden URL y clave originales. Conserva nombres y modelos. Clave vacia conserva la actual. Revisa antes de aplicar; los destinos deben autorizar la sincronizacion."),
	"provider_sync_authority":           relayWords("Instance administrator access and a verified private chat are required for multi-project Provider sync.", "跨项目同步 Provider 需要实例管理员权限，并在已核验的私聊中操作。", "跨專案同步 Provider 需要實例管理員權限及已核驗私聊。", "複数プロジェクトの同期には管理者権限と確認済み個人チャットが必要です。", "La sincronizacion requiere administrador de instancia y chat privado verificado."),
	"provider_sync_prepare_failed":      relayWords("Could not prepare sync. Reopen the edit: the original provider may have changed or its authentication cannot be compared safely. No edits were applied.", "无法生成同步预览：原 Provider 可能已变更，或认证方式无法可靠匹配。请重新打开编辑，尚未执行修改。", "無法產生同步預覽：原 Provider 可能已變更，或認證方式無法可靠匹配。請重新編輯，尚未修改。", "元の設定が変更されたか認証を比較できません。編集を開き直してください。変更は未適用です。", "No se pudo preparar: el proveedor cambio o su autenticacion no es comparable. Abre la edicion de nuevo. No se aplicaron cambios."),
	"provider_sync_summary":             relayWords("%d instances; %d matching providers; %d applied.", "%d 个实例，匹配 %d 个 Provider，已应用 %d 个。", "%d 個實例，相符 %d 個 Provider，已套用 %d 個。", "%d インスタンス、一致 %d 件、適用済み %d 件。", "%d instancias; %d proveedores coincidentes; %d aplicados."),
	"provider_sync_confirm_help":        relayWords("Confirm applies only the previewed matches. Changed projects are skipped with a conflict result. Updates reconnect affected agent processes while retaining conversation history. Offline or blocked instances are not retried automatically.", "确认只修改本次预览的匹配项，期间变更的项目会报冲突。更新会重连使用这些 Provider 的模型进程，保留会话历史。离线或无权限的实例不会自动重试。", "確認僅修改預覽相符項；期間變更的專案會回報衝突。更新會重連受影響的模型進程並保留歷史。離線或無權限實例不會自動重試。", "確認済みの一致項目だけを変更します。競合は個別に表示し、履歴を保持して対象プロセスを再接続します。自動再送はしません。", "Solo aplica coincidencias revisadas. Omite conflictos. Reconecta procesos afectados conservando historial. No reintenta destinos bloqueados o desconectados."),
	"provider_sync_ready":               relayWords("Ready to apply", "待确认应用", "待確認套用", "適用待ち", "Listo para aplicar"),
	"provider_sync_none":                relayWords("No matches", "没有匹配项", "沒有相符項", "一致なし", "Sin coincidencias"),
	"provider_sync_offline":             relayWords("Offline or paused; not applied", "离线或暂停，未应用", "離線或暫停，未套用", "オフライン・未適用", "Desconectado o pausado; sin aplicar"),
	"provider_sync_blocked":             relayWords("Authorization unavailable; not applied", "授权不可用，未应用", "授權不可用，未套用", "権限が利用不可・未適用", "Autorizacion no disponible; sin aplicar"),
	"provider_sync_permission_required": relayWords("Provider sync permission missing; not applied", "缺少 Provider 同步权限，未应用", "缺少 Provider 同步權限，未套用", "同期権限なし・未適用", "Falta permiso de sincronizacion; sin aplicar"),
	"provider_sync_version_unsupported": relayWords("Peer does not support this sync protocol; upgrade required", "对端不支持此同步协议，需要升级", "對端不支援此同步協定，需要升級", "同期プロトコル未対応・更新が必要", "El par no admite este protocolo; actualizacion necesaria"),
	"provider_sync_preview_failed":      relayWords("Peer supports sync but could not prepare this preview; not applied", "对端支持同步，但本次预览生成失败，未应用", "對端支援同步，但此次預覽失敗，未套用", "同期に対応していますがプレビューに失敗・未適用", "El par admite sincronizacion pero fallo la vista previa; sin aplicar"),
	"provider_sync_unverified":          relayWords("Peer capability or failure reason could not be verified; not applied", "无法核实对端能力或失败原因，未应用", "無法核實對端能力或失敗原因，未套用", "対応状況または失敗原因を確認できません・未適用", "No se pudo verificar capacidad o causa; sin aplicar"),
	"provider_sync_permission_help":     relayWords("Ask the administrator on %s to open /relay -> Collaboration settings -> Instances -> %s -> Allow Provider sync, then confirm there. Reopen this Provider edit for a new preview after permission is granted.", "请 %s 的实例管理员打开 /relay → 协作设置 → 实例管理 → %s → 允许 Provider 同步，并在该端确认。授权后重新打开本次 Provider 编辑，生成新预览。", "請 %s 的實例管理員開啟 /relay → 協作設定 → 實例管理 → %s → 允許 Provider 同步並確認；授權後重新編輯以產生預覽。", "%s の管理者が /relay の接続先 %s で同期を許可してください。許可後に編集を開き直します。", "Pide al administrador de %s que permita sincronizar desde %s en /relay. Despues vuelve a abrir la edicion."),
	"provider_sync_unsupported":         relayWords("Unsupported authentication or backend", "认证或后端不支持", "認證或後端不支援", "認証または実行環境が未対応", "Autenticacion o backend incompatible"),
	"provider_sync_applied":             relayWords("Applied", "已应用", "已套用", "適用済み", "Aplicado"),
	"provider_sync_stale":               relayWords("Changed since preview; not applied", "预览后配置有变更，未应用", "預覽後設定已變更，未套用", "プレビュー後に変更あり・未適用", "Cambio desde la vista previa; sin aplicar"),
	"provider_sync_failed":              relayWords("Save failed; not applied", "保存失败，未应用", "儲存失敗，未套用", "保存失敗・未適用", "Fallo al guardar; sin aplicar"),
	"provider_sync_unknown":             relayWords("Outcome not confirmed. Refresh this receipt before doing anything else; do not repeat the edit.", "结果尚未确认，请刷新原回执核实，不要重复修改。", "結果尚未確認，請重新整理原回執，勿重複修改。", "結果未確認です。再編集せず、この記録を更新してください。", "Resultado sin confirmar. Actualiza este recibo; no repitas la edicion."),
	"provider_sync_complete":            relayWords("Finished; see individual results", "执行结束，请查看逐项结果", "執行結束，請檢視逐項結果", "処理終了・個別結果を確認", "Finalizado; consulta cada resultado"),
	"provider_sync_grant":               relayWords("Allow Provider sync", "允许 Provider 同步", "允許 Provider 同步", "同期を許可", "Permitir sincronizacion"),
	"provider_sync_grant_help":          relayWords("Allow this peer's instance administrators to preview and update matching URL/key providers across all projects here. Pairing and directory access alone do not grant this. Remove the Provider sync rule here to revoke it. Task and directory permissions stay unchanged.", "允许该对端的实例管理员预览并更新本实例全部项目中 URL、Key 都匹配的 Provider。配对和目录权限不包含此授权；可在本页删除同步规则撤销。任务与目录权限不变。", "允許對端實例管理員預覽並更新本機全部專案中 URL、Key 都相符的 Provider。配對和目錄權限不含此授權；可刪除同步規則撤銷。", "接続先の管理者による一致設定の確認と更新を許可します。接続や一覧権限だけでは許可されません。このルールを削除すると取消できます。", "Permite a los administradores del par actualizar proveedores coincidentes en todos los proyectos. Vincular o listar no concede este permiso. Elimina la regla para revocarlo."),
	"relay_operation_provider_sync":     relayWords("Provider sync", "Provider 同步", "Provider 同步", "設定同期", "Sincronizacion de proveedores"),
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
