import XCTest

@MainActor
final class PreviewUITests: XCTestCase {
    var app: XCUIApplication!
    var currentScene = "测评 · 环境未就绪"
    private var suite = "full"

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
        app.launch()
        expectExists(app.windows["InferYard Studio · UI 调试"], timeout: 10)
        positionPreviewWindowForCapture(app.windows["InferYard Studio · UI 调试"])
        expectText("模拟数据模式")
    }

    override func tearDownWithError() throws {
        if let app, app.state != .notRunning {
            if let testRun, testRun.totalFailureCount > 0 {
                if app.windows["InferYard Studio · UI 调试"].exists {
                    keepScreenshot("Failed preview window")
                }
                let tree = XCTAttachment(string: app.debugDescription)
                tree.name = "Accessibility tree"
                tree.lifetime = .keepAlways
                add(tree)
            }
            app.terminate()
        }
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
        click("模型库")
        selectTab("模型")
        click("下载模型 · model-qwen3-0.6b-q8")
        expectText("已结束")
        let downloadedModel = "Qwen3-0.6B-Q8_0 · Qwen3-0.6B-Q8_0.gguf"
        let downloadedModelLabel = downloadedModel + " · GGUF"
        expectInstalledModelCard(title: downloadedModel, format: "GGUF")
        XCTAssertFalse(app.popUpButtons["模型"].exists, "Models must not offer an inline pair selector")
        // The sidebar benchmark entry switches to benchmarks without resetting
        // or confirming; the pair is chosen on the benchmark flow page.
        click("测评")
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
        // MyGo exports a button's name as its accessibility title, never its label.
        let report = app.buttons.matching(NSPredicate(format: "title BEGINSWITH %@", "打开报告 · preview-report-")).firstMatch
        wait("New task must preserve the generated report", timeout: 5) { report.exists }
    }

    private func cancellationAllowsAnotherTask() {
        click("开始测评")
        click("取消任务", timeout: 10)
        expectExists(app.buttons["确认取消任务"], timeout: 5)
        keepScreenshot("Cancel asks before discarding the run")
        click("确认取消任务")
        click("开始测评", timeout: 10)
        click("查看报告", timeout: 25)
        expectText("各类任务表现")
    }

    private func contextSpeedResultAndHistory() {
        prepareSpeed()
        let context128 = app.radioButtons["128k"]
        expectExists(context128, timeout: 3)
        context128.click()
        keepScreenshot("Context speed setup")
        click("开始专项测评")
        expectText("已完成 1 / 5 次测量")
        keepScreenshot("Context speed progress")
        click("查看结果", timeout: 15)
        expectText("有效 5/5 · 中位数")
        expectText("106294")
        for column in ["模型 / 引擎", "上下文（tokens）", "输入长度（tokens）", "输入处理（s）", "预填充（tok/s）", "解码（tok/s）"] {
            expectText(column)
        }
        XCTAssertFalse(text("各类任务表现").exists)
        XCTAssertTrue(text("128k").exists)
        XCTAssertFalse(text("131072").exists)
        keepScreenshot("Context speed result")
        expandFold("查看逐次测量")
        let measurements = app.tables["专项逐次测量"]
        expectExists(measurements, timeout: 5)
        click("返回历史任务")
        let row = app.tables["专项历史表"].tableRows.element(boundBy: 1)
        expectExists(row, timeout: 5)
        row.click()
        click("打开专项结果")
        expectText("有效 5/5 · 中位数")
        click("用此组合新开任务")
        expectText("先停止当前受管服务，再按所选上下文启动新任务。")
        click("停止当前服务")
        expectExists(app.buttons["确认停止当前服务"], timeout: 5)
        click("确认停止当前服务")
        click("开始专项测评")
        expectText("已完成 1 / 5 次测量")
    }

    private func contextSpeedFailureMissingAndReadRetry() {
        prepareSpeed()
        app.checkBoxes["下次操作模拟失败"].click()
        click("开始专项测评")
        expectText("engine_start_failed")
        expectText("已完成 0 / 5 次测量")
        click("用此组合新开任务")
        app.checkBoxes["下次专项模拟缺测"].click()
        click("开始专项测评")
        click("查看结果", timeout: 15)
        expectText("有效 4/5 · 未形成完整汇总")
        expectText("未形成完整汇总，原因见下方诊断详情。")
        XCTAssertFalse(text("第 5 次：缺少最终计时记录、部分速度指标缺测").exists)
        keepScreenshot("Context speed missing timing")
        let diagnostics = app.disclosureTriangles["查看诊断详情"]
        revealInContent(diagnostics)
        diagnostics.click()
        expectText("第 5 次：缺少最终计时记录、部分速度指标缺测")
        expectText("第 5 次缺测：输入处理：缺少最终计时记录；预填充：缺少最终计时记录；解码：缺少最终计时记录")
        for code in ["final_timing_missing", "five_valid_samples_required"] {
            let rawCode = app.descendants(matching: .any).matching(
                NSPredicate(format: "label CONTAINS %@ OR title CONTAINS %@", code, code)
            ).firstMatch
            XCTAssertFalse(rawCode.exists, "Reason code \(code) must not leak into localized diagnostics")
        }
        keepScreenshot("Context speed missing timing diagnostics")
        click("返回历史任务")
        let row = app.tables["专项历史表"].tableRows.element(boundBy: 2)
        expectExists(row, timeout: 5)
        row.click()
        app.checkBoxes["下次操作模拟失败"].click()
        click("打开专项结果")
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
        click("前往模型库")
        expectText("推荐组合")
        selectTab("引擎")
        expectText("PolyStrata")
        XCTAssertFalse(text("Windows x64").exists)
        XCTAssertFalse(text("Linux x64").exists)
        keepScreenshot("Recommendations for this Mac")
        selectTab("推荐")
        click("下载推荐组合")
        click("返回任务")
        let engineTrigger = app.menuButtons["引擎"].firstMatch
        wait("downloaded engine becomes selectable", timeout: 15) {
            engineTrigger.exists && engineTrigger.isEnabled
        }
        let modelTrigger = app.menuButtons["测评模型"].firstMatch
        expectExists(modelTrigger, timeout: 5)
        XCTAssertFalse(modelTrigger.isEnabled, "Model dropdown must stay disabled until an engine is selected")
        chooseEngine("[GPU · Metal] mlx-lm · 0.32.2")
        wait("downloaded resources unlock benchmark", timeout: 15) {
            self.app.buttons["开始测评"].exists && self.app.buttons["开始测评"].isEnabled
        }
        XCTAssertEqual(String(describing: app.checkBoxes["zh-core"].value ?? ""), "1")
        XCTAssertEqual(String(describing: app.checkBoxes["zh-svg-pelican"].value ?? ""), "1")
        expectBundleLabels()
        revealInContent(app.buttons["开始测评"])
        keepScreenshot("First use ready to benchmark")
        click("开始测评")
        expectText("zh-core · 运行中")
        expectText("zh-svg-pelican · 排队中")
        XCTAssertFalse(text("单次运行不支持断点续跑；请重新运行该配置。").exists)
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
        queue.click()
        click("查看报告", timeout: 25)
        expectText("各类任务表现")
    }

    private func resourceChartsAndSourceSelection() {
        XCTAssertFalse(text("服务 CPU %").exists)
        XCTAssertFalse(text("传感器温度 °C").exists)
        expectText("服务进程内存 GiB曲线")
        let memoryChart = text("可用内存 GiB曲线")
        revealInContent(memoryChart)
        keepScreenshot("Dense memory samples without empty CPU and temperature plots")
        selectScene("资源 · CPU 与多路温度")
        expectText("服务 CPU %曲线")
        expectText("传感器温度 °C曲线")
        XCTAssertFalse(app.popUpButtons["传感器温度 °C来源"].exists)
        expectText("AppleSMC:Tg0C")
        let chart = text("传感器温度 °C曲线")
        revealInContent(chart)
        XCTAssertTrue(chart.isHittable)
        keepScreenshot("CPU curve and temperature plot without source dropdown")
        // The sample table lives inside a fold; expand it before asserting rows.
        expandFold("原始采样数值")
        let table = app.tables["资源采样数值表"]
        expectExists(table, timeout: 5)
        XCTAssertTrue(table.staticTexts.matching(NSPredicate(format: "value == %@", "AppleSMC:Tg0C")).firstMatch.exists)
        XCTAssertTrue(table.staticTexts.matching(NSPredicate(format: "value == %@", "AppleSMC:Tp0C")).firstMatch.exists)
        keepScreenshot("Sample table keeps all temperature sensor measurements")
    }

    private func batchReportSelectorAndOverview() {
        expectText("批次运行总览")
        expectText("7 次运行")
        expectText("PolyStrata · 8K")
        expectExists(app.tables["批次运行总览表"], timeout: 5)
        XCTAssertFalse(text("local_openai_v1").exists, "Raw internal adapter name must not appear in report UI")
        keepScreenshot("Batch report overview with 7 runs")

        let runPicker = app.popUpButtons["选择运行"].firstMatch
        expectExists(runPicker, timeout: 5)
        runPicker.click()
        let runList = app.scrollViews["选择运行"].firstMatch
        expectExists(runList, timeout: 5)
        let search = app.textFields["搜索运行"].firstMatch
        expectExists(search, timeout: 5)
        keepScreenshot("Batch report run selector popup open")

        search.click()
        search.typeText("32K")
        let targetOption = runList.staticTexts["Qwen3.6-35B-A3B-8bit"].firstMatch
        expectExists(targetOption, timeout: 5)
        XCTAssertFalse(runList.staticTexts["Preview-Small.gguf"].exists, "Search filter must narrow dropdown options")
        targetOption.click()
        wait("run selector closes after choosing 32K run", timeout: 5) { !runList.exists }
        expectText("上下文长度：32K")
        expectText("引擎：vLLM · GPU · Metal · 8 线程")

        click("上一次运行")
        expectText("GPT-OSS-20B-MXFP4-Q8")
        expectText("69.00")

        click("收起批次总览")
        wait("batch overview collapses", timeout: 5) { !self.app.tables["批次运行总览表"].exists }
        click("展开批次总览")
        expectExists(app.tables["批次运行总览表"], timeout: 5)

        click("返回报告列表")
        expectExists(app.buttons["Preview-Model-Q4.gguf 等 7 个模型"], timeout: 5)
        click("展开其余 2 次运行")
        expectExists(app.buttons["收起运行列表"], timeout: 5)
        keepScreenshot("Reports list multi-model card expanded")
        click("Qwen3.8-Flash-Next-Q2_0 · PolyStrata · 8K · 答案通过 11 / 13")
        expectText("引擎：PolyStrata · GPU · Metal · 8 线程")
    }

    private func multiServiceAndExitRecovery() {
        expectText("2 个受管服务运行中 · 已占内存 8.5 GiB · 可用内存 25.7 GiB")
        expectExists(app.buttons["Preview-Model-Q4.gguf"], timeout: 5)
        expectExists(app.buttons["Preview-Small.gguf"], timeout: 5)
        expectExists(app.buttons["复制接口地址 · 局域网 0.0.0.0:8080"], timeout: 5)
        expectExists(app.buttons["复制接口地址 · 127.0.0.1:48858"], timeout: 5)
        expectText("已接管后台进程")
        expectText("端口 8080 · 32K")
        expectText("PID 51802 · http://127.0.0.1:11434")
        keepScreenshot("Multi-service overview with adopted LAN and external Ollama")

        click("Preview-Small.gguf")
        click("调用示例 · Preview-Small.gguf")
        expectText("http://127.0.0.1:48858/v1")
        click("发一条测试请求")
        expectText("HTTP 200 · 延迟 128 ms")
        keepScreenshot("Service usage drawer live probe HTTP 200")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("service usage drawer closes", timeout: 5) { !self.app.dialogs["调用示例"].exists }

        click("停止 · Preview-Small.gguf")
        click("确认停止")
        wait("stopped service card leaves active list", timeout: 5) {
            !self.app.buttons["停止 · Preview-Small.gguf"].exists
        }

        selectScene("服务 · 意外退出与最近启动")
        expectText("服务意外退出")
        expectText("退出码 137")
        expectText("llama_new_context_with_model: kv_size = 32768\nggml_metal_buffer_init: failed to allocate buffer (out of memory)\nprocess terminated with signal SIGKILL")
        keepScreenshot("Unexpected OOM service exit alert")
        click("用相同参数重启")
        wait("exit notice clears after restart", timeout: 10) {
            !self.text("服务意外退出").exists
        }
    }

    private func updateAndNotifications() {
        expectText("v0.0.17 → v0.10.0")
        keepScreenshot("Update available dialog")
        click("立即更新")
        click("取消下载", timeout: 5)
        expectExists(app.buttons["立即更新"], timeout: 5)
        click("关闭")

        selectScene("通知 · 叠卡横幅与通知中心")
        expectText("报告已生成")
        XCTAssertFalse(text("结果已保存，可查看实时详情或生成报告。").exists)
        click("通知（4 条未处理）")
        expectText("结果已保存，可查看实时详情或生成报告。")
        keepScreenshot("Notification bell center with 4 items")
        let inboxScroll = app.popovers["通知列表"].scrollViews.firstMatch
        expectExists(inboxScroll, timeout: 5)
        let retryButton = inboxScroll.buttons["查看并重试"].firstMatch
        expectExists(retryButton, timeout: 5)
        inboxScroll.scroll(byDeltaX: 0, deltaY: -120)
        wait("notification retry button is hittable", timeout: 5) { retryButton.isHittable }
        retryButton.click()
        expectTab("引擎")
        click("通知（3 条未处理）")
        click("全部已读")
        expectText("暂无未处理通知。")
    }

    private func lmStudioBindingFailureKeepsCompletedScope() {
        revealInContent(app.buttons["开始测评"])
        click("开始测评")
        expectText("zh-svg-pelican · 等待连接 LM Studio", timeout: 15)
        let pid = app.textFields["新的后台 PID"]
        expectExists(pid, timeout: 5)
        revealInContent(pid)
        keepScreenshot("LM Studio waits for a fresh second-scope service")
        pid.click()
        pid.typeText("4002")
        app.checkBoxes["下次操作模拟失败"].click()
        click("连接并继续此测评题集")
        click("重试未完成的测评题集", timeout: 10)
        expectExists(pid, timeout: 5)
        revealInContent(pid)
        pid.click()
        pid.typeText("4003")
        click("连接并继续此测评题集")
        expectText("zh-svg-pelican · 运行中")
        XCTAssertFalse(text("zh-core · 运行中").exists, "A completed scope must not run again")
        XCTAssertFalse(text("inferyard 拒绝执行").exists, "The previous failure card must not remain after a successful retry")
        keepScreenshot("LM Studio retries only the unfinished scope")
        click("查看报告", timeout: 20)
        expectText("local.gguf")
        expectText("各类任务表现")
    }
}
