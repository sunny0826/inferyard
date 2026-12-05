import XCTest

@MainActor
extension PreviewUITests {
    /// #15: Cross-machine report comparison, create-from-history drawer, SVG source fold, and Share Card dialog.
    func reportCompareCreateSVGAndShareCard() {
        expectText("980.0 ms")
        expectText("31.2 tok/s")
        expectText("Qwen3-32B-Q8_0")
        for dead in ["峰值工作集", "峰值温度", "TTFT"] {
            XCTAssertFalse(text(dead).exists, "Dead comparison row \(dead) must not render")
        }
        keepScreenshot("Cross-machine report comparison")
        click("返回报告列表")

        // Create report from History drawer opens cleanly on completed benchmark scene.
        selectScene("测评 · 已完成")
        click("报告")
        click("从历史运行生成报告")
        expectExists(app.buttons["生成报告"], timeout: 5)
        keepScreenshot("Create report from history drawer")
        app.typeKey(XCUIKeyboardKey.escape, modifierFlags: [])
        wait("create report drawer closes", timeout: 5) {
            !self.app.buttons["生成报告"].exists
        }

        // Animated Pelican SVG report: raw <svg source starts collapsed and expands on click.
        selectScene("报告 · 鹈鹕 SVG 动图")
        expectText("SVG 生成展示")
        expectText("svg-pelican-01")
        let svgSource = app.descendants(matching: .any).matching(
            NSPredicate(format: "label CONTAINS %@ OR value CONTAINS %@", "<svg", "<svg")
        ).firstMatch
        XCTAssertFalse(svgSource.exists, "Raw <svg source must start collapsed")
        expandFold("查看 SVG 源码")
        expectExists(svgSource, timeout: 5)
        keepScreenshot("Pelican SVG showcase with source expanded")

        // Share Card export dialog: switch template & portrait ratio and copy rendered PNG.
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

    /// #16: Remote Nodes pairing (zero-IP + install OS toggle + confirm), remote services/tunnels/logs,
    /// remote library hardware recommendations, and node configuration drawer.
    func remoteNodesPairingServicesLibraryAndConfig() {
        expectTextContaining("inferyard join 839-204")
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

        selectScene("机器 · 远端模型库（推荐与下载）")
        expectExists(app.buttons["选择推荐方案 · polystrata-qwen38-coder-iq1-m"], timeout: 5)
        expectExists(app.buttons["一键安装并下载到 Win-RTX4090"], timeout: 5)
        selectTab("模型")
        expectTextContaining("全显存运行")

        selectScene("机器 · 机器配置与离线快照")
        let nameField = app.textFields["显示名称"].firstMatch
        expectExists(nameField, timeout: 5)
        nameField.click()
        nameField.typeText("-v2")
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

    /// #17: Settings appearance, About diagnostics copy, and live en <-> zh-Hans language switching
    /// with zero leaked raw i18n keys.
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
        // Switch live UI language to English and assert top-level navigation updates cleanly.
        selectSegment("English", in: contentScrollView, reveal: true)
        expectExists(app.buttons["Benchmarks"], timeout: 5)
        expectExists(app.buttons["Services"], timeout: 5)
        expectExists(app.buttons["Library"], timeout: 5)
        expectExists(app.buttons["Reports"], timeout: 5)
        expectExists(app.buttons["Settings"], timeout: 5)
        for leaked in ["nav.benchmarks", "settings.language.", "settings.appearance."] {
            let raw = app.descendants(matching: .any).matching(
                NSPredicate(format: "label CONTAINS %@ OR title CONTAINS %@", leaked, leaked)
            ).firstMatch
            XCTAssertFalse(raw.exists, "Raw i18n key prefix \(leaked) must not leak in English mode")
        }
        keepScreenshot("Settings switched live to English")

        // Restore zh-Hans locale so window ends cleanly in default preview language.
        selectSegment("简体中文", in: contentScrollView, reveal: true)
        expectExists(app.buttons["测评"], timeout: 5)
        expectExists(app.buttons["设置"], timeout: 5)
    }
}
