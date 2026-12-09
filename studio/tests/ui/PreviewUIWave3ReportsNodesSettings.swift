import XCTest

@MainActor
extension PreviewUITests {
    func reportCompareCreateSVGAndShareCard() {
        expectText("980.0 ms")
        expectText("31.2 tok/s")
        expectText("Qwen3-32B-Q8_0")
        for dead in ["峰值工作集", "峰值温度", "TTFT"] {
            XCTAssertFalse(text(dead).exists, "Dead comparison row \(dead) must not render")
        }
        keepScreenshot("Cross-machine report comparison")
        click("返回报告列表")

        selectScene("测评 · 已完成")
        click("报告")
        click("从历史运行生成报告")
        expectExists(app.buttons["生成报告"], timeout: 5)
        keepScreenshot("Create report from history drawer")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("create report drawer closes", timeout: 5) {
            !self.app.buttons["生成报告"].exists
        }

        selectScene("报告 · 鹈鹕 SVG 动图")
        expectText("SVG 生成展示")
        expectText("svg-pelican-01")
        let svgSource = textContaining("<svg")
        XCTAssertFalse(svgSource.exists, "Raw <svg source must start collapsed")
        expandFold("查看 SVG 源码")
        expectExists(svgSource, timeout: 5)
        keepScreenshot("Pelican SVG showcase with source expanded")

        selectScene("导出测评图")
        selectSegment("帕累托前沿")
        selectSegment("竖版")
        keepScreenshot("Share card pareto portrait preview")
        click("复制图片")
        expectTextContaining("已复制测评图", timeout: 5)
        click("关闭")
        wait("share card dialog closes", timeout: 5) {
            !self.app.buttons["复制图片"].exists
        }
    }

    func remoteNodesPairingServicesLibraryAndConfig() {
        expectTextContaining("inferyardd node join 839-204")
        click("复制配对命令")
        keepScreenshot("Remote nodes zero-IP pairing modal")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("pairing modal closes", timeout: 5) { !self.app.buttons["复制配对命令"].exists }

        selectScene("机器 · 首次安装与跨网段配对")
        expectTextContaining("curl -fsSL http://192.168.1.25:48860/839204 | sh")
        selectSegment("Windows")
        let winCmd = textContaining("irm http://192.168.1.25:48860/839204 | iex")
        expectExists(winCmd, timeout: 5)
        keepScreenshot("Remote nodes Windows install bootstrap command")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("install pairing modal closes", timeout: 5) { !winCmd.exists }

        selectScene("机器 · 配对确认卡")
        click("确认接入并进入该机器")
        wait("pairing approval closes add modal", timeout: 5) {
            !self.app.buttons["确认接入并进入该机器"].exists
        }

        selectScene("机器 · 远端服务与本地映射")
        expectTextContaining("http://127.0.0.1:18001/v1")
        click("日志")
        let logEntry = textContaining("preview logs for qwen-win")
        expectExists(logEntry, timeout: 5)
        keepScreenshot("Remote services with local tunnel and log viewer")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("remote log drawer closes", timeout: 5) { !logEntry.exists }

        selectScene("远端 · 模型与引擎")
        expectText("为你推荐 · Win-RTX4090")
        expectText("本机 #1 首选推荐")
        let remoteSpotCTA = contentScrollView.buttons.matching(
            NSPredicate(format: "title BEGINSWITH %@ OR label BEGINSWITH %@", "下载此模型 · ", "下载此模型 · ")
        ).firstMatch
        expectExists(remoteSpotCTA, timeout: 5)
        click("模型")
        expectText("最佳")

        selectScene("机器 · 机器配置与离线快照")
        let nameField = app.textFields["显示名称"].firstMatch
        expectExists(nameField, timeout: 5)
        nameField.click()
        typeLiteralText(nameField, "-v2")
        let saveNameBtn = app.buttons["保存名称"].firstMatch
        expectExists(saveNameBtn, timeout: 5)
        keepScreenshot("Remote node configuration drawer")
        click("保存名称")
        wait("renamed node persisted and save button disables", timeout: 5) {
            saveNameBtn.exists && !saveNameBtn.isEnabled
        }
        expectTextContaining("-v2", timeout: 5)
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("node config drawer closes", timeout: 5) { !saveNameBtn.exists }
    }

    func settingsAppearanceLiveLanguageAndAbout() {
        click("设置")
        expectTab("通用")
        let darkSeg = selectSegment("深色", in: contentScrollView, reveal: true)
        wait("Dark theme segment becomes selected", timeout: 5) {
            darkSeg.isSelected || String(describing: darkSeg.value ?? "") == "1"
        }
        let lightSeg = selectSegment("浅色", in: contentScrollView, reveal: true)
        wait("Light theme segment becomes selected", timeout: 5) {
            lightSeg.isSelected || String(describing: lightSeg.value ?? "") == "1"
        }

        selectTab("关于")
        expectText("关于 InferYard Studio")
        click("复制版本信息")
        expectText("已复制版本信息（模拟）", timeout: 5)
        keepScreenshot("Settings about tab with diagnostics")

        selectTab("通用")
        selectSegment("English", in: contentScrollView, reveal: true)
        expectExists(app.buttons["Benchmarks"], timeout: 5)
        expectExists(app.buttons["Reports"], timeout: 5)
        expectExists(app.buttons["Settings"], timeout: 5)
        for leaked in ["nav.benchmarks", "settings.language.", "settings.appearance.", "workspace.inference"] {
            let raw = app.descendants(matching: .any).matching(
                NSPredicate(format: "label CONTAINS %@ OR title CONTAINS %@", leaked, leaked)
            ).firstMatch
            XCTAssertFalse(raw.exists, "Raw i18n key prefix \(leaked) must not leak in English mode")
        }
        switchWorkspace("Inference workspace")
        expectExists(app.buttons["Overview"], timeout: 5)
        expectExists(app.buttons["Services"], timeout: 5)
        expectExists(app.buttons["Models"], timeout: 5)
        expectExists(app.buttons["Engines"], timeout: 5)
        keepScreenshot("Settings switched live to English")

        click("Settings")
        selectTab("General")
        selectSegment("简体中文", in: contentScrollView, reveal: true)
        expectExists(app.buttons["总览"], timeout: 5)
        expectExists(app.buttons["服务"], timeout: 5)
        expectExists(app.buttons["模型"], timeout: 5)
        expectExists(app.buttons["引擎"], timeout: 5)
        expectExists(app.buttons["设置"], timeout: 5)
    }
}
