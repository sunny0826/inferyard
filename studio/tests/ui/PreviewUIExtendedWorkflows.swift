import XCTest

@MainActor
extension PreviewUITests {
    func resourceChartsAndSourceSelection() {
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
        expandFold("原始采样数值")
        let table = app.tables["资源采样数值表"]
        expectExists(table, timeout: 5)
        XCTAssertTrue(table.staticTexts.matching(NSPredicate(format: "value == %@", "AppleSMC:Tg0C")).firstMatch.exists)
        XCTAssertTrue(table.staticTexts.matching(NSPredicate(format: "value == %@", "AppleSMC:Tp0C")).firstMatch.exists)
        keepScreenshot("Sample table keeps all temperature sensor measurements")
    }

    func batchReportSelectorAndOverview() {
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
        typeLiteralText(search, "32K")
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
        click("展开 7 次运行")
        expectExists(app.buttons["收起运行列表"], timeout: 5)
        keepScreenshot("Reports list multi-model card expanded")
        click("Qwen3.8-Flash-Next-Q2_0 · PolyStrata · 8K · 答案通过 11 / 13")
        expectText("引擎：PolyStrata · GPU · Metal · 8 线程")
    }

    func multiServiceAndExitRecovery() {
        expectText("运行服务")
        expectText("2 个运行实例")
        expectText("受管内存")
        expectText("8.5")
        expectText("可用内存")
        expectText("25.7")
        expectExists(app.buttons["Preview-Model-Q4.gguf"], timeout: 5)
        expectExists(app.buttons["Preview-Small.gguf"], timeout: 5)
        expectExists(app.buttons["复制服务地址 · 局域网 0.0.0.0:8080"], timeout: 5)
        expectExists(app.buttons["复制服务地址 · 127.0.0.1:48858"], timeout: 5)
        let adoptedLabel = app.staticTexts.matching(
            NSPredicate(format: "label CONTAINS %@", "已接管后台进程")
        ).firstMatch
        expectExists(adoptedLabel, timeout: 10)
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

    func updateAndNotifications() {
        expectText("v0.0.17 → v0.10.0")
        keepScreenshot("Update available dialog")
        click("立即更新")
        click("取消下载", timeout: 5)
        expectExists(app.buttons["立即更新"], timeout: 5)
        click("关闭")

        selectScene("通知 · 叠卡横幅与通知中心")
        expectText("报告已生成")
        XCTAssertFalse(text("结果已保存，可查看实时详情或生成报告。").exists)
        click("通知（4 条未读）")
        expectText("结果已保存，可查看实时详情或生成报告。")
        keepScreenshot("Notification bell center with 4 items")
        let inboxScroll = app.popovers["通知列表"].scrollViews.firstMatch
        expectExists(inboxScroll, timeout: 5)
        let retryButton = inboxScroll.buttons["查看并重试"].firstMatch
        expectExists(retryButton, timeout: 5)
        inboxScroll.scroll(byDeltaX: 0, deltaY: -120)
        wait("notification retry button is hittable", timeout: 5) { retryButton.isHittable }
        retryButton.click()
        expectText("已安装的引擎")
        click("通知（3 条未读）")
        click("全部已读")
        expectText("暂无未读通知。")
    }

    func lmStudioBindingFailureKeepsCompletedScope() {
        let pelican = app.checkBoxes["zh-svg-pelican"].firstMatch
        expectExists(pelican, timeout: 5)
        if String(describing: pelican.value ?? "") == "0" {
            revealInContent(pelican)
            pelican.click()
        }
        revealInContent(app.buttons["开始测评"])
        click("开始测评")
        expectText("zh-svg-pelican · 等待连接 LM Studio", timeout: 15)
        let pid = app.textFields["新的后台 PID"]
        expectExists(pid, timeout: 5)
        revealInContent(pid)
        keepScreenshot("LM Studio waits for a fresh second-scope service")
        pid.click()
        typeLiteralText(pid, "4002")
        app.checkBoxes["下次操作模拟失败"].click()
        click("连接并继续此测评题集")
        click("重试未完成的测评题集", timeout: 10)
        expectExists(pid, timeout: 5)
        revealInContent(pid)
        pid.click()
        typeLiteralText(pid, "4003")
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
