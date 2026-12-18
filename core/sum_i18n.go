package core

type sumLabels struct {
	title, instance, unavailable, empty, note                                                     string
	dims                                                                                          [4]string
	periods                                                                                       [6]string
	prev, next, detail, overview, refresh                                                         string
	turns, calls, hit, input, output, read, write, thinking, tools, success, failed, retries, avg string
	chart, noChart, noSamples, perDay, top                                                        string
	view, other, remainingInput, sparse                                                           string
	views                                                                                         [8]string
}

var sumTranslations = map[Language]sumLabels{
	LangEnglish: {"Usage summary", "Instance", "Statistics unavailable", "No recorded turns", "? unavailable · * partial coverage. Cache hit by input tokens.",
		[4]string{"Agent", "Project", "Provider", "Model"}, [6]string{"Today", "Yesterday", "7 days", "30 days", "This month", "All time"},
		"Previous", "Next", "Show details", "Overview", "Refresh", "Turns", "Calls", "Hit", "In", "Out", "Cache read", "Write", "Reasoning", "Tools", "Success", "Failed", "Retries", "Avg",
		"Metric", "Hide charts", "No measurements for this metric", "Daily", "Top %d",
		"View", "Other", "Other input", "Too few consecutive days. Bars show recorded values only.",
		[8]string{"Auto", "Donut", "Pie", "Columns", "Daily line", "Daily area", "Compare groups", "Token breakdown"}},
	LangChinese: {"用量统计", "当前实例", "统计暂不可用", "暂无已记录的轮次", "? 暂无数据 · * 部分上报。命中率按输入 Token 计算。",
		[4]string{"Agent", "机器人项目", "供应商", "模型"}, [6]string{"今天", "昨天", "近 7 天", "近 30 天", "本月", "全部"},
		"上一页", "下一页", "查看详情", "返回概览", "刷新", "轮次", "模型调用", "命中率", "输入", "输出", "缓存读", "缓存写", "推理", "工具", "成功率", "失败", "自动重试", "平均",
		"指标", "隐藏图表", "该指标暂无上报数据", "每日趋势", "前 %d 项",
		"图表", "其他", "其余输入", "日期不连续或不足两天，改用柱状图展示已上报的数据。",
		[8]string{"自动", "环形图", "饼图", "柱状图", "每日折线图", "每日面积图", "多组趋势对比", "Token 堆叠柱图"}},
	LangTraditionalChinese: {"用量統計", "目前實例", "統計暫不可用", "暫無已記錄的輪次", "? 暫無資料 · * 部分回報。命中率按輸入 Token 計算。",
		[4]string{"Agent", "機器人專案", "供應商", "模型"}, [6]string{"今天", "昨天", "近 7 天", "近 30 天", "本月", "全部"},
		"上一頁", "下一頁", "查看詳情", "返回概覽", "重新整理", "輪次", "模型呼叫", "命中率", "輸入", "輸出", "快取讀取", "快取寫入", "推理", "工具", "成功率", "失敗", "自動重試", "平均",
		"指標", "隱藏圖表", "此指標暫無回報資料", "每日趨勢", "前 %d 項",
		"圖表", "其他", "其餘輸入", "日期不連續或不足兩天，改用直條圖顯示已回報的資料。",
		[8]string{"自動", "環形圖", "圓餅圖", "直條圖", "每日折線圖", "每日面積圖", "多組趨勢比較", "Token 堆疊圖"}},
	LangJapanese: {"使用量集計", "インスタンス", "統計を利用できません", "記録されたターンはありません", "? 不明 · * 一部のみ。ヒット率は入力トークン基準。",
		[4]string{"エージェント", "プロジェクト", "プロバイダー", "モデル"}, [6]string{"今日", "昨日", "過去7日", "過去30日", "今月", "全期間"},
		"前へ", "次へ", "詳細を表示", "概要", "更新", "ターン", "呼出", "ヒット率", "入力", "出力", "読込", "書込", "推論", "ツール", "成功率", "失敗", "再試行", "平均",
		"指標", "グラフを隠す", "この指標のデータはありません", "日別推移", "上位 %d 件",
		"グラフ", "その他", "その他の入力", "連続した日付が不足しています。記録のある値を棒で表示します。",
		[8]string{"自動", "ドーナツ", "円", "縦棒", "日別折れ線", "日別面", "グループ比較", "トークン積み上げ"}},
	LangSpanish: {"Resumen de uso", "Instancia", "Estadísticas no disponibles", "Sin turnos registrados", "? sin datos · * parcial. Aciertos según tokens de entrada.",
		[4]string{"Agente", "Proyecto", "Proveedor", "Modelo"}, [6]string{"Hoy", "Ayer", "7 días", "30 días", "Este mes", "Todo"},
		"Anterior", "Siguiente", "Ver detalles", "Resumen", "Actualizar", "Turnos", "Llamadas", "Aciertos", "Entrada", "Salida", "Lectura", "Escritura", "Razón", "Herramientas", "Éxito", "Fallos", "Reintentos", "Media",
		"Métrica", "Ocultar gráficos", "Sin datos para esta métrica", "Por día", "Primeros %d",
		"Gráfico", "Otros", "Otra entrada", "Faltan días consecutivos. Las barras muestran solo valores registrados.",
		[8]string{"Auto", "Anillo", "Circular", "Columnas", "Línea diaria", "Área diaria", "Comparación", "Tokens apilados"}},
}
