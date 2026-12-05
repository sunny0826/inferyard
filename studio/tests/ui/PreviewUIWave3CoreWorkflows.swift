import XCTest

@MainActor
extension PreviewUITests {
    /// #11: CLI outdated failure + retry recovery, and long-report pagination (> 50 cases).
    func cliOutdatedUpgradeAndLongReportPagination() {
        expectText("CLI 需要升级")
        app.checkBoxes["下次操作模拟失败"].click()
        click("升级 CLI")
        // Failed upgrade must leave upgrade CTA available for retry.
        expectExists(app.buttons["升级 CLI"], timeout: 10)
        keepScreenshot("CLI outdated upgrade failed and retryable")
        click("升级 CLI")
        wait("CLI upgrade banner clears after retry succeeds", timeout: 10) {
            !self.text("CLI 需要升级").exists
        }

        // Long report pagination (> 50 cases -> page 1 <-> page 2).
        selectScene("报告 · 长表与缺测")
        expectText("preview-case-000")
        XCTAssertFalse(text("preview-case-051").exists, "Page 2 rows must not render on page 1")
        click("下一页")
        expectText("preview-case-051")
        keepScreenshot("Long report case table page 2")
        click("上一页")
        expectText("preview-case-000")
    }

    /// #12: Best Config / Sweep parameter grid, 2-round combo exclusion, and recommended preset save.
    func sweepConfigComboAndRecommendedPreset() {
        expectTextContaining("zh-core")
        click("开始最佳配置")
        expectExists(app.buttons["取消批次"], timeout: 10)
        keepScreenshot("Sweep parameter grid live batch started")
        click("取消批次")
        wait("parameter grid batch cancelled", timeout: 5) {
            !self.app.buttons["取消批次"].exists
        }

        // Two-round combo funnel: incompatible combo excluded, Round 1 launches & cancels cleanly.
        selectScene("最佳配置 · 选组合配置")
        expectTextContaining("引擎无法加载该模型")
        click("开始最佳配置")
        expectExists(app.buttons["取消批次"], timeout: 10)
        click("取消批次")
        wait("combo batch cancelled", timeout: 5) {
            !self.app.buttons["取消批次"].exists
        }

        // Completed combo recommendation: verify tie-faster winner and save as named preset.
        selectScene("最佳配置 · 有推荐")
        expectText("推荐配置")
        expectTextContaining("通过率持平")
        click("存为预设")
        expectExists(app.buttons["保存预设"], timeout: 5)
        keepScreenshot("Sweep recommended winner save preset form")
        click("保存预设")
        wait("preset save form closes after saving", timeout: 5) {
            !self.app.buttons["保存预设"].exists
        }
    }

    /// #13: Service parameters drawer (tuning tier, named preset, start) & orphaned service recovery.
    func serviceParamsPresetsAndOrphanRecovery() {
        selectSegment("高吞吐并发")
        click("另存为命名预设")
        let presetField = app.textFields["预设名称"].firstMatch
        expectExists(presetField, timeout: 5)
        presetField.click()
        presetField.typeText("Fast-Preset")
        expectExists(app.buttons["保存"], timeout: 5)
        keepScreenshot("Service params drawer named preset save")
        click("保存")
        click("启动服务")
        wait("service starts and closes params drawer", timeout: 10) {
            !self.app.buttons["启动服务"].exists
        }

        // Orphaned service recovery on Services page.
        selectScene("服务 · 遗留服务恢复")
        click("服务")
        expectTextContaining("遗留受管服务")
        keepScreenshot("Orphaned service recovery banner")
        click("停止遗留服务")
        expectExists(app.buttons["确认停止遗留服务"], timeout: 5)
        click("确认停止遗留服务")
        wait("orphaned service banner clears after stop", timeout: 10) {
            !self.text("遗留受管服务").exists
        }
    }

    /// #14: Library extra model directories, unavailable model edge state, ineligible engine, one-click update.
    func libraryExtraRootsEdgeStatesAndEngineUpdate() {
        expectTextContaining("DeepSeek-R1-Distill-32B-Q4_K_M.gguf")
        expectTextContaining("/preview/extra-models")
        click("添加常见目录 · LM Studio")
        expectTextContaining("/preview/.lmstudio/models")
        click("移除目录 · /preview/extra-models")
        wait("removed extra model root chip disappears", timeout: 5) {
            !self.text("/preview/extra-models").exists
        }
        keepScreenshot("Library extra model roots updated")

        selectTab("引擎")
        expectText("不可用")
        click("检查引擎更新")
        click("更新 preview-engine · llama-server", timeout: 10)
        expectTextContaining("b11146", timeout: 10)
        keepScreenshot("Library engine updated to b11146")
    }
}
