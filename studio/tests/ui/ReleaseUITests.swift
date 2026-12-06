import XCTest

@MainActor
final class ReleaseUITests: StudioUITestCase {
    override var screenshotWindow: XCUIElement { app.windows["InferYard Studio"] }
    override var failureScreenshotName: String { "Failed production window" }
    override var defaultClickTimeout: TimeInterval { 10 }

    override func setUpWithError() throws {
        try launchStudioApp(
            appEnvKey: "INFERYARD_RELEASE_APP",
            homeEnvKey: "INFERYARD_RELEASE_HOME",
            skipReason: "Production package smoke requires run_release.py",
            activate: false,
            windowTimeout: 15,
            exactWindowTitle: "InferYard Studio"
        )
    }

    func testProductionPagesAndRealReport() {
        switchWorkspace("测评工作区", timeout: 10)
        click("报告")
        expectTab("测评报告", timeout: 10)
        openRealReport()
        switchWorkspace("推理工作区", timeout: 10)
        click("模型")
        expectText("已安装的模型")
        expectExists(app.buttons["下载设置"], timeout: 10)
        openAndCloseHardwareStatus()
        click("服务")
        expectText("受管服务")
        click("设置")
        expectText("工作区目录")
        guard let workspace = ProcessInfo.processInfo.environment["INFERYARD_RELEASE_WORKSPACE"], !workspace.isEmpty else {
            XCTFail("Missing INFERYARD_RELEASE_WORKSPACE")
            return
        }
        expectText(workspace)
        keepScreenshot("Production settings")
        switchWorkspace("测评工作区", timeout: 10)
        click("报告")
        openRealReport()
    }

    private func openAndCloseHardwareStatus() {
        let hardware = app.buttons.matching(
            NSPredicate(format: "title BEGINSWITH %@ OR label BEGINSWITH %@", "本机硬件 · ", "本机硬件 · ")
        ).firstMatch
        expectExists(hardware, timeout: 10)
        wait("Hardware status button is enabled", timeout: 10) { hardware.isEnabled && hardware.isHittable }
        hardware.click()
        expectExists(app.buttons["刷新设备"], timeout: 10)
        hardware.click()
        wait("Hardware popover closes", timeout: 10) { !self.app.buttons["刷新设备"].exists }
    }

    private func openRealReport() {
        let open = app.buttons.matching(NSPredicate(format: "title BEGINSWITH %@", "打开报告 · ")).firstMatch
        expectExists(open, timeout: 20)
        open.click()
        expectText("各类任务表现", timeout: 20)
        expectExists(app.buttons["返回报告列表"], timeout: 10)
        keepScreenshot("Production real report")
        click("返回报告列表")
    }
}
