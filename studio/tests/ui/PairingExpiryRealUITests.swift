import XCTest

@MainActor
final class PairingExpiryRealUITests: XCTestCase {
    var app: XCUIApplication!

    override func setUpWithError() throws {
        continueAfterFailure = false
        let env = ProcessInfo.processInfo.environment
        guard let appPath = env["INFERYARD_PAIRING_UI_APP"],
              let home = env["INFERYARD_PAIRING_UI_HOME"],
              !appPath.isEmpty, !home.isEmpty else {
            throw XCTSkip("Real pairing expiry UI E2E requires run_pairing_expiry.py")
        }
        app = XCUIApplication(url: URL(fileURLWithPath: appPath))
        app.launchEnvironment["HOME"] = home
        app.launchEnvironment["MYGO_LOCALE"] = "zh-Hans"
        if let pythonPath = env["INFERYARD_PAIRING_UI_PYTHONPATH"], !pythonPath.isEmpty {
            app.launchEnvironment["PYTHONPATH"] = pythonPath
        }
        app.launch()
        expectExists(app.windows["InferYard Studio"], timeout: 20)
        XCTAssertFalse(app.windows["InferYard Studio · UI 调试"].exists)
    }

    override func tearDownWithError() throws {
        if let app, app.state != .notRunning {
            if let testRun, testRun.totalFailureCount > 0 {
                keepScreenshot("Failed pairing expiry window")
                let tree = XCTAttachment(string: app.debugDescription)
                tree.name = "Accessibility tree"
                tree.lifetime = .keepAlways
                add(tree)
            }
            app.terminate()
        }
    }

    func testRealPairingDialogIdleAcrossFiveMinuteExpiry() {
        let env = ProcessInfo.processInfo.environment
        let expiryTimeout = TimeInterval(env["INFERYARD_PAIRING_EXPIRY_TIMEOUT"] ?? "") ?? 340
        let minElapsedSeconds = TimeInterval(env["INFERYARD_PAIRING_MIN_ELAPSED"] ?? "") ?? 285

        // 1. Open Add Remote Node dialog from sidebar `+` button.
        let addButton = app.buttons["添加远端机器"].firstMatch
        expectExists(addButton, timeout: 15)
        wait("Add remote node button enabled", timeout: 10) { addButton.isEnabled }
        let dialogOpenStart = ProcessInfo.processInfo.systemUptime
        addButton.click()

        let waitingElem = app.staticTexts.matching(
            NSPredicate(format: "label BEGINSWITH %@", "正在等待新机器连入 · 配对码 ")
        ).firstMatch
        expectExists(waitingElem, timeout: 15)
        let initialWaitingLabel = waitingElem.label

        let cmdElem = app.staticTexts.matching(
            NSPredicate(format: "label BEGINSWITH %@", "inferyard join ")
        ).firstMatch
        expectExists(cmdElem, timeout: 10)

        let copyButton = app.buttons["复制配对命令"].firstMatch
        expectExists(copyButton, timeout: 10)
        XCTAssertTrue(copyButton.isEnabled, "Copy button must be enabled while pairing code is active")

        let countdownElem = app.staticTexts.matching(
            NSPredicate(format: "label MATCHES %@", "^0[0-5]:[0-5][0-9]$")
        ).firstMatch
        expectExists(countdownElem, timeout: 10)
        let initialCountdown = countdownElem.label
        keepScreenshot("01-pairing-active")

        // 2. Verify countdown ticks down on an idle window without any mouse/keyboard input.
        wait("Pairing countdown must tick down autonomously on idle window", timeout: 10) {
            countdownElem.exists && countdownElem.label != initialCountdown
        }
        keepScreenshot("02-pairing-countdown-ticking")

        // 3. Leave the native window completely idle across the real 5-minute TTL boundary.
        let expiredText = app.descendants(matching: .any).matching(
            NSPredicate(format: "label == %@ OR value == %@", "配对码已过期，请刷新后重试。", "配对码已过期，请刷新后重试。")
        ).firstMatch
        wait(
            "Pairing dialog must transition to expired state automatically without user interaction",
            timeout: expiryTimeout,
            pollInterval: 1.0
        ) {
            expiredText.exists
        }
        let elapsedSeconds = ProcessInfo.processInfo.systemUptime - dialogOpenStart
        XCTAssertGreaterThanOrEqual(
            elapsedSeconds,
            minElapsedSeconds,
            "Expected real ~5-minute TTL idle transition, got \(Int(elapsedSeconds))s"
        )
        wait("Copy button must disable after expiry", timeout: 5) { !copyButton.isEnabled }
        keepScreenshot("03-pairing-expired")

        // 4. Refresh after expiry and verify a new pairing code + active countdown + install mode.
        let refreshButton = app.buttons["刷新配对码"].firstMatch
        expectExists(refreshButton, timeout: 10)
        refreshButton.click()

        wait("Refreshed pairing session must issue a new pairing code", timeout: 15) {
            waitingElem.exists && waitingElem.label != initialWaitingLabel
        }
        wait("Copy button must re-enable after refresh", timeout: 10) { copyButton.isEnabled }
        expectExists(countdownElem, timeout: 10)
        keepScreenshot("04-pairing-refreshed")

        let installMode = app.buttons["首次安装 / 跨网段"].firstMatch
        let installRadio = app.radioButtons["首次安装 / 跨网段"].firstMatch
        if installMode.exists {
            installMode.click()
        } else if installRadio.exists {
            installRadio.click()
        }
        let curlCmd = app.staticTexts.matching(
            NSPredicate(format: "label BEGINSWITH %@", "curl -fsSL http://")
        ).firstMatch
        expectExists(curlCmd, timeout: 10)
        keepScreenshot("05-pairing-install-mode")

        let closeButton = app.buttons["关闭"].firstMatch
        if closeButton.exists {
            closeButton.click()
        }
    }

    private func expectExists(_ element: XCUIElement, timeout: TimeInterval) {
        wait("Element must exist: \(element)", timeout: timeout) { element.exists }
    }

    private func wait(
        _ description: String,
        timeout: TimeInterval,
        pollInterval: TimeInterval = 0.2,
        condition: @escaping () -> Bool
    ) {
        let deadline = ProcessInfo.processInfo.systemUptime + timeout
        while true {
            if condition() { return }
            let remaining = deadline - ProcessInfo.processInfo.systemUptime
            if remaining <= 0 {
                XCTFail(description)
                return
            }
            RunLoop.current.run(until: Date().addingTimeInterval(min(pollInterval, remaining)))
        }
    }

    private func keepScreenshot(_ name: String) {
        let attachment = XCTAttachment(screenshot: app.windows["InferYard Studio"].screenshot())
        attachment.name = name
        attachment.lifetime = .keepAlways
        add(attachment)
    }
}
