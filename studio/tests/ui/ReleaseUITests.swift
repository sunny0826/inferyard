import XCTest

@MainActor
final class ReleaseUITests: XCTestCase {
    var app: XCUIApplication!

    override func setUpWithError() throws {
        continueAfterFailure = false
        let environment = ProcessInfo.processInfo.environment
        guard let appPath = environment["INFERYARD_RELEASE_APP"],
              let home = environment["INFERYARD_RELEASE_HOME"], !appPath.isEmpty, !home.isEmpty else {
            throw XCTSkip("Production package smoke requires run_release.py")
        }
        app = XCUIApplication(url: URL(fileURLWithPath: appPath))
        app.launchEnvironment["HOME"] = home
        app.launchEnvironment["MYGO_LOCALE"] = "zh-Hans"
        app.launch()
        expectExists(app.windows["InferYard Studio"], timeout: 15)
        XCTAssertFalse(app.windows["InferYard Studio · UI 调试"].exists)
    }

    override func tearDownWithError() throws {
        if let app, app.state != .notRunning {
            if let testRun, testRun.totalFailureCount > 0 {
                keepScreenshot("Failed production window")
                let tree = XCTAttachment(string: app.debugDescription)
                tree.name = "Accessibility tree"
                tree.lifetime = .keepAlways
                add(tree)
            }
            app.terminate()
        }
    }

    func testProductionPagesAndRealReport() {
        switchWorkspace("测评工作区")
        click("报告")
        expectTab("测评报告")
        openRealReport()
        switchWorkspace("推理工作区")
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
        switchWorkspace("测评工作区")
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

    private func click(_ label: String) {
        let button = app.buttons[label].firstMatch
        expectExists(button, timeout: 10)
        wait("Button is enabled: \(label)", timeout: 10) { button.isEnabled }
        button.click()
    }

    private func switchWorkspace(_ name: String) {
        let predicate = NSPredicate(format: "title == %@ OR label == %@", name, name)
        let radio = app.radioButtons.matching(predicate).firstMatch
        let tab = app.tabs.matching(predicate).firstMatch
        let btn = app.buttons.matching(predicate).firstMatch
        var found = radio
        wait("Missing workspace segment: \(name)", timeout: 10) {
            if radio.exists { found = radio; return true }
            if tab.exists { found = tab; return true }
            if btn.exists { found = btn; return true }
            return false
        }
        wait("Workspace segment is hittable: \(name)", timeout: 10) { found.exists && found.isHittable }
        found.click()
    }

    private func expectText(_ value: String, timeout: TimeInterval = 10) {
        let element = app.descendants(matching: .any).matching(
            NSPredicate(format: "label == %@ OR value == %@", value, value)
        ).firstMatch
        wait("Missing text: \(value)", timeout: timeout) { element.exists }
    }

    private func expectTab(_ name: String, timeout: TimeInterval = 10) {
        let predicate = NSPredicate(format: "title == %@ OR label == %@", name, name)
        let tabElement = app.tabs.matching(predicate).firstMatch
        let radioElement = app.radioButtons.matching(predicate).firstMatch
        wait("Missing tab: \(name)", timeout: timeout) {
            tabElement.exists || radioElement.exists
        }
    }

    private func expectExists(_ element: XCUIElement, timeout: TimeInterval) {
        wait("Element must exist: \(element)", timeout: timeout) { element.exists }
    }

    private func wait(_ description: String, timeout: TimeInterval, condition: @escaping () -> Bool) {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return }
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            if remaining <= 0 {
                XCTFail(description)
                return
            }
            RunLoop.current.run(until: Date().addingTimeInterval(min(0.1, remaining)))
        }
    }

    private func keepScreenshot(_ name: String) {
        let attachment = XCTAttachment(screenshot: app.windows["InferYard Studio"].screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
