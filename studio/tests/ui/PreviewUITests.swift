import XCTest

@MainActor
final class PreviewUITests: StudioUITestCase {
    var currentScene = "测评 · 环境未就绪"
    private var suite = "full"

    override var screenshotWindow: XCUIElement { app.windows["InferYard Studio · UI 调试"] }
    override var failureScreenshotName: String { "Failed preview window" }
    override var defaultPollInterval: TimeInterval { 0.1 }
    override var defaultClickTimeout: TimeInterval { 5 }

    override func revealBeforeClick(_ element: XCUIElement) {
        revealInContent(element)
    }

    override func click(_ label: String, timeout: TimeInterval? = nil) {
        let content = contentScrollView
        let contentButton = content.buttons[label].firstMatch
        let button = contentButton.exists ? contentButton : app.buttons[label].firstMatch
        wait("button \(label) is enabled", timeout: timeout ?? defaultClickTimeout) {
            button.exists && button.isEnabled && (contentButton.exists || button.isHittable)
        }
        if contentButton.exists { revealInContent(button) }
        button.click()
    }

    override func setUpWithError() throws {
        continueAfterFailure = false
        suite = ProcessInfo.processInfo.environment["INFERYARD_UI_SUITE"] ?? "full"
        guard ["daily", "full"].contains(suite) else {
            XCTFail("Unknown native UI suite: \(suite)")
            return
        }
        app = XCUIApplication()
        app.launchArguments = ["--debug-ui"]
        app.launchEnvironment["MYGO_LOCALE"] = "zh-Hans"
        app.launchEnvironment["INFERYARD_DEBUG_CLOCK_SCALE"] = "2"
        app.launch()
        expectExists(screenshotWindow, timeout: 10)
        positionPreviewWindowForCapture(screenshotWindow)
        expectText("模拟数据模式")
        dismissSystemNotificationIfNeeded()
    }

    func testPreviewWorkflowsInOneWindow() {
        let workflows: [(name: String, scene: String?, daily: Bool, run: () -> Void)] = [
            ("BenchmarkFromPreparationToReport", nil, false, benchmarkFromPreparationToReport),
            ("CancellationAllowsAnotherTask", "测评 · 待运行", false, cancellationAllowsAnotherTask),
            ("ContextSpeedResultAndHistory", "测评 · 待运行", true, contextSpeedResultAndHistory),
            ("ContextSpeedFailureMissingAndReadRetry", "测评 · 待运行", false, contextSpeedFailureMissingAndReadRetry),
            ("FirstUseWithoutLocalAssets", "首次使用 · 无资源", true, firstUseWithoutLocalAssets),
            ("ResourceChartsAndSourceSelection", "资源 · 密集采样与缺测", true, resourceChartsAndSourceSelection),
            ("BatchReportSelectorAndOverview", "报告 · 多模型对比报告", true, batchReportSelectorAndOverview),
            ("MultiServiceAndExitRecovery", "服务 · 多服务并行与外部发现", true, multiServiceAndExitRecovery),
            ("UpdateAndNotifications", "更新 · 发现新版本", false, updateAndNotifications),
            ("LMStudioBindingFailureKeepsCompletedScope", "测评 · LM Studio 手动绑定", false, lmStudioBindingFailureKeepsCompletedScope),
            ("CLIOutdatedUpgradeAndLongReportPagination", "测评 · CLI 版本过旧与升级", false, cliOutdatedUpgradeAndLongReportPagination),
            ("SweepConfigComboAndRecommendedPreset", "最佳配置 · 调参数", true, sweepConfigComboAndRecommendedPreset),
            ("ServiceParamsPresetsAndOrphanRecovery", "服务 · 启动模型服务弹窗（先引擎后模型）", false, serviceParamsPresetsAndOrphanRecovery),
            ("LibraryExtraRootsEdgeStatesAndEngineUpdate", "模型 · 边界状态", false, libraryExtraRootsEdgeStatesAndEngineUpdate),
            ("ReportCompareCreateSVGAndShareCard", "报告 · 跨机同屏并排对比", true, reportCompareCreateSVGAndShareCard),
            ("RemoteNodesPairingServicesLibraryAndConfig", "机器 · 免 IP 快速配对", true, remoteNodesPairingServicesLibraryAndConfig),
            ("SettingsAppearanceLiveLanguageAndAbout", "测评 · 待运行", false, settingsAppearanceLiveLanguageAndAbout),
        ]
        let selected = workflows.filter { suite == "full" || $0.daily }
        let coverage = XCTAttachment(string: "Suite: \(suite)\n" + selected.map(\.name).joined(separator: "\n"))
        coverage.name = "Native UI suite coverage"
        coverage.lifetime = .keepAlways
        add(coverage)
        for workflow in selected {
            XCTContext.runActivity(named: workflow.name) { _ in
                if let scene = workflow.scene { selectScene(scene) }
                workflow.run()
            }
        }
    }

    private func benchmarkFromPreparationToReport() {
        prepare()
        expectText("架构 llama · 约 4.0 GiB")
        expectBundleLabels()
        keepScreenshot("Benchmark setup with single stage heading")
        switchWorkspace("推理工作区")
        click("模型")
        let catalogSearch = app.textFields["搜索可下载模型、架构或引擎…"].firstMatch
        expectExists(catalogSearch, timeout: 5)
        catalogSearch.click()
        typeLiteralText(catalogSearch, "Qwen3-0.6B")
        click("对比 Qwen3-0.6B 的 2 个变体")
        click("Q8_0 llama-cpp")
        click("下载此模型 · model-qwen3-0.6b-q8")
        expectText("已结束")
        let downloadedModel = "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf"
        let downloadedModelLabel = downloadedModel + " · GGUF"
        expectInstalledModelCard(title: downloadedModel, format: "GGUF")
        XCTAssertFalse(app.popUpButtons["模型"].exists, "Models must not offer an inline pair selector")
        switchWorkspace("测评工作区")
        chooseModel(downloadedModelLabel)
        XCTAssertFalse(app.buttons["确认开始新任务"].exists, "Task nav must not ask to confirm")
        click("开始测评")
        let cancelTaskBtn = app.buttons["取消任务"].firstMatch
        expectExists(cancelTaskBtn, timeout: 10)
        XCTAssertFalse(app.buttons["查看实时详情"].exists, "Merged running task page must not render separate 查看实时详情 button")
        expectText("实时进度")
        keepScreenshot("Task running with inline live details")
        let progress = app.staticTexts.matching(NSPredicate(format: "label ENDSWITH %@", " / 120 题")).firstMatch
        expectExists(progress, timeout: 5)
        let before = progress.label
        wait("inline detail progress changes", timeout: 10) { progress.label != before }
        click("查看报告", timeout: 25)
        expectText(downloadedModel)
        expectText("120 个有效样本")
        expectText("各类任务表现")
        expectText("吞吐")
        expectText("输出内容块到达间隔")
        revealInContent(text("输出内容块到达间隔"))
        keepScreenshot("Report throughput and output-interval cards")
        click("新任务")
        click("测评")
        expectTab("当前任务")
        selectTab("运行历史")
        expectText("运行历史表")
        click("报告")
        expectTab("测评报告")
        let report = app.buttons.matching(NSPredicate(format: "title BEGINSWITH %@", "打开报告 · preview-report-")).firstMatch
        wait("New task must preserve the generated report", timeout: 5) { report.exists }
    }

    private func cancellationAllowsAnotherTask() {
        dismissSystemNotificationIfNeeded()
        click("开始测评")
        let cancelBtn = app.buttons["取消任务"].firstMatch
        let confirmBtn = app.buttons["确认取消任务"].firstMatch
        wait("Cancel button becomes hittable", timeout: 10) {
            cancelBtn.exists && cancelBtn.isEnabled && cancelBtn.isHittable
        }
        cancelBtn.click()
        if !poll(timeout: 1.5, condition: { confirmBtn.exists }) {
            dismissSystemNotificationIfNeeded()
            if !confirmBtn.exists && cancelBtn.exists && cancelBtn.isHittable {
                cancelBtn.click()
            }
        }
        expectExists(confirmBtn, timeout: 5)
        keepScreenshot("Cancel asks before discarding the run")
        if dismissSystemNotificationIfNeeded() || !confirmBtn.exists {
            if !confirmBtn.exists && cancelBtn.exists {
                wait("Cancel button is clickable again", timeout: 5) { cancelBtn.exists && cancelBtn.isHittable }
                cancelBtn.click()
                expectExists(confirmBtn, timeout: 5)
            }
        }
        wait("Cancel confirmation button is clickable", timeout: 5) {
            confirmBtn.exists && confirmBtn.isEnabled && confirmBtn.isHittable
        }
        confirmBtn.click()
        if !poll(timeout: 1.5, condition: { !confirmBtn.exists && !cancelBtn.exists }) {
            if dismissSystemNotificationIfNeeded() {
                let note = XCTAttachment(string: "Retried 确认取消任务 after a system dialog stole focus")
                note.lifetime = .keepAlways
                add(note)
            }
            app.activate()
            if !confirmBtn.exists && cancelBtn.exists {
                wait("Cancel button is clickable on retry", timeout: 5) { cancelBtn.exists && cancelBtn.isHittable }
                cancelBtn.click()
            }
            if confirmBtn.exists {
                wait("Cancel confirmation is clickable again", timeout: 5) { confirmBtn.exists && confirmBtn.isHittable }
                confirmBtn.click()
            }
            wait("Cancel confirmation closes after retry", timeout: 5) { !confirmBtn.exists }
        }
        click("开始测评", timeout: 10)
        click("查看报告", timeout: 25)
        expectText("各类任务表现")
    }

    private func contextSpeedResultAndHistory() {
        prepareSpeed()
        let context128 = app.radioButtons["128K"]
        expectExists(context128, timeout: 3)
        context128.click()
        keepScreenshot("Context speed setup")
        click("开始长上下文速度")
        expectText("已完成 1 / 5 次测量")
        keepScreenshot("Context speed progress")
        click("查看结果", timeout: 15)
        expectText("有效 5/5 · 中位数")
        expectText("106294")
        for column in ["模型 / 引擎", "上下文（token）", "输入长度（token）", "输入耗时（s）", "预填充（tok/s）", "解码（tok/s）"] {
            expectText(column)
        }
        XCTAssertFalse(text("各类任务表现").exists)
        XCTAssertTrue(text("128K").exists)
        XCTAssertFalse(text("131072").exists)
        keepScreenshot("Context speed result")
        expandFold("查看逐次测量")
        let measurements = app.tables["长上下文速度逐次测量"]
        expectExists(measurements, timeout: 5)
        click("返回历史任务")
        let row = app.tables["长上下文速度历史表"].tableRows.element(boundBy: 1)
        expectExists(row, timeout: 5)
        row.click()
        click("打开长上下文速度结果")
        expectText("有效 5/5 · 中位数")
        click("用此组合新开任务")
        expectText("先停止当前受管服务，再按所选上下文启动新任务。")
        click("停止当前服务")
        expectExists(app.buttons["确认停止当前服务"], timeout: 5)
        click("确认停止当前服务")
        click("开始长上下文速度")
        expectText("已完成 1 / 5 次测量")
    }

    private func contextSpeedFailureMissingAndReadRetry() {
        prepareSpeed()
        app.checkBoxes["下次操作模拟失败"].click()
        click("开始长上下文速度")
        expectText("engine_start_failed")
        expectText("已完成 0 / 5 次测量")
        click("用此组合新开任务")
        app.checkBoxes["下次长上下文测速模拟缺测"].click()
        click("开始长上下文速度")
        click("查看结果", timeout: 15)
        expectText("有效 4/5 · 未形成完整汇总")
        expectText("未形成完整汇总，原因见下方诊断详情。")
        XCTAssertFalse(text("第 5 次：缺少最终计时记录、部分速度指标缺测").exists)
        keepScreenshot("Context speed missing timing")
        let diagnostics = app.disclosureTriangles["查看诊断详情"]
        revealInContent(diagnostics)
        diagnostics.click()
        expectText("第 5 次：缺少最终计时记录、部分速度指标缺测")
        expectText("第 5 次缺测：输入耗时：缺少最终计时记录；预填充：缺少最终计时记录；解码：缺少最终计时记录")
        for code in ["final_timing_missing", "five_valid_samples_required"] {
            let rawCode = app.descendants(matching: .any).matching(
                NSPredicate(format: "label CONTAINS %@ OR title CONTAINS %@", code, code)
            ).firstMatch
            XCTAssertFalse(rawCode.exists, "Reason code \(code) must not leak into localized diagnostics")
        }
        keepScreenshot("Context speed missing timing diagnostics")
        click("返回历史任务")
        let row = app.tables["长上下文速度历史表"].tableRows.element(boundBy: 2)
        expectExists(row, timeout: 5)
        row.click()
        app.checkBoxes["下次操作模拟失败"].click()
        click("打开长上下文速度结果")
        expectText("模拟结果读取失败，可重试。")
        keepScreenshot("Context speed read error")
        click("重新读取结果")
        expectText("有效 4/5 · 未形成完整汇总")
    }

    private func firstUseWithoutLocalAssets() {
        expectFirstUseGuide()
        click("准备环境")
        expectText("准备模型与引擎")
        XCTAssertFalse(text("工作区进度").exists)
        XCTAssertFalse(app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", "操作失败（")).firstMatch.exists)
        keepScreenshot("First use with no local assets")
        click("前往总览")
        expectText("为你推荐 · 本机")
        expectText("本机 #1 首选推荐")
        click("引擎")
        expectText("PolyStrata")
        XCTAssertFalse(text("Windows x64").exists)
        XCTAssertFalse(text("Linux x64").exists)
        keepScreenshot("Recommendations for this Mac")
        click("安装 · mlx-lm")
        click("总览")
        let spotlightDownload = contentScrollView.buttons.matching(
            NSPredicate(format: "title BEGINSWITH %@ OR label BEGINSWITH %@", "下载此模型 · ", "下载此模型 · ")
        ).firstMatch
        wait("spotlight primary download CTA is enabled", timeout: 10) {
            spotlightDownload.exists && spotlightDownload.isEnabled
        }
        revealInContent(spotlightDownload)
        spotlightDownload.click()
        expectText("就绪", timeout: 15)
        switchWorkspace("测评工作区")
        let engineTrigger = app.popUpButtons["引擎"].firstMatch
        wait("downloaded engine becomes selectable", timeout: 15) {
            engineTrigger.exists && engineTrigger.isEnabled
        }
        let modelTrigger = app.popUpButtons["测评模型"].firstMatch
        expectExists(modelTrigger, timeout: 5)
        XCTAssertFalse(modelTrigger.isEnabled, "Model dropdown must stay disabled until an engine is selected")
        chooseEngine("[GPU · Metal] mlx-lm · 0.32.2")
        wait("downloaded resources unlock benchmark", timeout: 15) {
            self.app.buttons["开始测评"].exists && self.app.buttons["开始测评"].isEnabled
        }
        XCTAssertEqual(String(describing: app.checkBoxes["zh-core"].value ?? ""), "1")
        XCTAssertEqual(String(describing: app.checkBoxes["zh-svg-pelican"].value ?? ""), "0")
        expectBundleLabels()
        app.checkBoxes["zh-svg-pelican"].click()
        XCTAssertEqual(String(describing: app.checkBoxes["zh-svg-pelican"].value ?? ""), "1")
        revealInContent(app.buttons["开始测评"])
        keepScreenshot("First use ready to benchmark")
        click("开始测评")
        expectText("zh-core · 运行中")
        expectText("zh-svg-pelican · 排队中")
        XCTAssertFalse(text("单次运行不支持续测；请重新运行该配置。").exists)
        keepScreenshot("Active benchmark without recovery warning")
        let engine = app.buttons["引擎 · 运行中"]
        expectExists(engine, timeout: 10)
        engine.click()
        let stop = app.buttons["停止引擎"]
        expectExists(stop, timeout: 3)
        XCTAssertFalse(stop.isEnabled, "Running tasks must protect the engine")
        keepScreenshot("Engine panel remains available during benchmark")
        engine.click()
        wait("engine panel closed after a second click", timeout: 5) { !self.app.buttons["停止引擎"].exists }
        let queue = app.buttons.matching(NSPredicate(format: "title BEGINSWITH %@", "测评 1 · 等待 ")).firstMatch
        expectExists(queue, timeout: 5)
        queue.click()
        expectText("任务队列", timeout: 3)
        keepScreenshot("Task icon opens live queue panel")
        let queueClose = app.buttons.matching(NSPredicate(format: "title BEGINSWITH %@", "测评 ")).firstMatch
        if queueClose.exists && queueClose.isHittable {
            queueClose.click()
        }
        click("查看报告", timeout: 25)
        expectText("各类任务表现")
    }
}
