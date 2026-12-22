import Mobilebridge
import UIKit
import UniformTypeIdentifiers

/// One screen for the engine proof of concept. It routes no device traffic:
/// only the "TCP test" button sends data through the engine.
final class ViewController: UIViewController, UIDocumentPickerDelegate {
    private let engine = MobilebridgeNewEngine()!

    // Start/Stop can block, so each kind of work has its own queue.
    private let controlQueue = DispatchQueue(label: "engine.control")
    private let statusQueue = DispatchQueue(label: "engine.status")
    private let probeQueue = DispatchQueue(label: "engine.probe")

    private let profileField = UITextField()
    private let resolversView = UITextView()
    private let hostField = UITextField()
    private let portField = UITextField()
    private let statusLabel = UILabel()
    private let resultLabel = UILabel()
    private let testButton = UIButton(type: .system)
    private var timer: Timer?

    /// The Go parser enforces the same limit.
    private let maxResolverFileBytes = 256 * 1024

    override func viewDidLoad() {
        super.viewDidLoad()
        view.backgroundColor = .systemBackground

        configure(profileField, placeholder: "stormdns://…")
        profileField.isSecureTextEntry = true  // the URI contains the key
        configure(hostField, placeholder: "TCP test host (public HTTP or echo server)")
        configure(portField, placeholder: "Port")
        portField.keyboardType = .numberPad
        portField.text = "80"

        resolversView.font = .monospacedSystemFont(ofSize: 14, weight: .regular)
        resolversView.autocorrectionType = .no
        resolversView.autocapitalizationType = .none
        resolversView.smartDashesType = .no
        resolversView.layer.borderColor = UIColor.separator.cgColor
        resolversView.layer.borderWidth = 1
        resolversView.layer.cornerRadius = 6
        resolversView.heightAnchor.constraint(equalToConstant: 140).isActive = true

        statusLabel.text = "Status: idle"
        statusLabel.numberOfLines = 0
        resultLabel.numberOfLines = 0
        resultLabel.font = .preferredFont(forTextStyle: .footnote)

        testButton.setTitle("TCP test", for: .normal)
        testButton.addTarget(self, action: #selector(runTest), for: .touchUpInside)

        let controls = UIStackView(arrangedSubviews: [
            button("Start", #selector(start)), button("Stop", #selector(stop)), testButton,
        ])
        controls.distribution = .fillEqually

        let stack = UIStackView(arrangedSubviews: [
            label("Profile URI"), profileField,
            label("Resolvers, one per line"), resolversView,
            button("Import .txt file", #selector(importFile)),
            hostField, portField, controls, statusLabel, resultLabel,
        ])
        stack.axis = .vertical
        stack.spacing = 8
        stack.translatesAutoresizingMaskIntoConstraints = false

        let scroll = UIScrollView()
        scroll.keyboardDismissMode = .interactive
        scroll.translatesAutoresizingMaskIntoConstraints = false
        scroll.addSubview(stack)
        view.addSubview(scroll)

        let guide = view.safeAreaLayoutGuide
        NSLayoutConstraint.activate([
            scroll.topAnchor.constraint(equalTo: guide.topAnchor),
            scroll.bottomAnchor.constraint(equalTo: guide.bottomAnchor),
            scroll.leadingAnchor.constraint(equalTo: guide.leadingAnchor),
            scroll.trailingAnchor.constraint(equalTo: guide.trailingAnchor),
            stack.topAnchor.constraint(equalTo: scroll.contentLayoutGuide.topAnchor, constant: 16),
            // Room to scroll the lower controls above the keyboard.
            stack.bottomAnchor.constraint(equalTo: scroll.contentLayoutGuide.bottomAnchor, constant: -320),
            stack.leadingAnchor.constraint(equalTo: scroll.frameLayoutGuide.leadingAnchor, constant: 16),
            stack.trailingAnchor.constraint(equalTo: scroll.frameLayoutGuide.trailingAnchor, constant: -16),
        ])
    }

    // MARK: - Actions

    @objc private func start() {
        view.endEditing(true)
        let uri = profileField.text ?? ""
        let resolvers = resolversView.text ?? ""
        resultLabel.text = ""
        controlQueue.async { [weak self] in
            guard let self = self else { return }
            do {
                let directory = try Self.dataDirectory()
                try self.engine.start(uri, resolverText: resolvers, dataDir: directory.path)
                DispatchQueue.main.async { self.beginPolling() }
            } catch {
                DispatchQueue.main.async { self.resultLabel.text = error.localizedDescription }
                self.refreshStatus()
            }
        }
    }

    @objc private func stop() {
        view.endEditing(true)
        statusLabel.text = "Status: stopping"
        controlQueue.async { [weak self] in
            guard let self = self else { return }
            do {
                try self.engine.stop()
            } catch {
                DispatchQueue.main.async { self.resultLabel.text = error.localizedDescription }
            }
            self.refreshStatus()
        }
    }

    @objc private func runTest() {
        view.endEditing(true)
        let host = hostField.text ?? ""
        guard !host.isEmpty, let port = Int(portField.text ?? "") else {
            resultLabel.text = "Enter a test host and port."
            return
        }
        testButton.isEnabled = false
        resultLabel.text = "Testing…"
        probeQueue.async { [weak self] in
            guard let self = self else { return }
            var error: NSError?
            let result = self.engine.testTCPThroughSOCKS(host, port: port, timeoutMillis: 60_000, error: &error)
            DispatchQueue.main.async {
                self.testButton.isEnabled = true
                self.resultLabel.text = error.map { "FAILED: \($0.localizedDescription)" } ?? result
            }
        }
    }

    @objc private func importFile() {
        let picker = UIDocumentPickerViewController(forOpeningContentTypes: [.plainText], asCopy: true)
        picker.delegate = self
        present(picker, animated: true)
    }

    func documentPicker(_ controller: UIDocumentPickerViewController, didPickDocumentsAt urls: [URL]) {
        guard let url = urls.first else { return }
        defer { try? FileManager.default.removeItem(at: url) }  // asCopy made a temporary copy
        do {
            let size = try url.resourceValues(forKeys: [.fileSizeKey]).fileSize ?? 0
            guard size <= maxResolverFileBytes else {
                resultLabel.text = "File is larger than 256 KB."
                return
            }
            resolversView.text = try String(contentsOf: url, encoding: .utf8)
            resultLabel.text = "File imported. It is checked when you press Start."
        } catch {
            resultLabel.text = "Could not read the file as UTF-8 text."
        }
    }

    // MARK: - Status

    private func beginPolling() {
        timer?.invalidate()
        // A suspended app loses its sockets, so keep the screen on during tests.
        UIApplication.shared.isIdleTimerDisabled = true
        timer = Timer.scheduledTimer(withTimeInterval: 1, repeats: true) { [weak self] _ in
            self?.refreshStatus()
        }
        refreshStatus()
    }

    private func refreshStatus() {
        statusQueue.async { [weak self] in
            guard let self = self else { return }
            let status = self.engine.status()
            let error = self.engine.lastError()
            let port = self.engine.localSOCKSPort()
            DispatchQueue.main.async { self.show(status: status, error: error, port: port) }
        }
    }

    private func show(status: String, error: String, port: Int) {
        var text = "Status: \(status)"
        if status == MobilebridgeStatusConnected { text += " (SOCKS5 on 127.0.0.1:\(port))" }
        if !error.isEmpty { text += "\nLast error: \(error)" }
        statusLabel.text = text

        if status == MobilebridgeStatusIdle || status == MobilebridgeStatusError {
            timer?.invalidate()
            timer = nil
            UIApplication.shared.isIdleTimerDisabled = false
        }
    }

    // MARK: - Helpers

    private static func dataDirectory() throws -> URL {
        var url = try FileManager.default
            .url(for: .applicationSupportDirectory, in: .userDomainMask, appropriateFor: nil, create: true)
            .appendingPathComponent("engine", isDirectory: true)
        try FileManager.default.createDirectory(at: url, withIntermediateDirectories: true)
        var values = URLResourceValues()
        values.isExcludedFromBackup = true
        try url.setResourceValues(values)
        return url
    }

    private func configure(_ field: UITextField, placeholder: String) {
        field.placeholder = placeholder
        field.borderStyle = .roundedRect
        field.autocorrectionType = .no
        field.autocapitalizationType = .none
    }

    private func label(_ text: String) -> UILabel {
        let label = UILabel()
        label.text = text
        label.font = .preferredFont(forTextStyle: .headline)
        return label
    }

    private func button(_ title: String, _ action: Selector) -> UIButton {
        let button = UIButton(type: .system)
        button.setTitle(title, for: .normal)
        button.addTarget(self, action: action, for: .touchUpInside)
        return button
    }
}
