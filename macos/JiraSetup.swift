// Jira Setup: enter the Atlassian email, a Jira API token and a Tempo API token, check them, save them; add the jira-cli
// plugin to Claude Code. All logic is in the jira CLI (`check --json`, then `login`)
// and the claude CLI (`plugin ... --json`); this only shows the result.
import SwiftUI

let jira = "/usr/local/bin/jira"
/// The plugin's directory marketplace, installed by the .pkg (scripts/package-macos.sh).
let pluginMarketplaceDir = "/usr/local/share/jira-cli/claude-plugin"
/// Build settings stamped into Info.plist by scripts/package-macos.sh (PLUGIN_MARKETPLACE, JIRA_SITE_URL).
/// The fallbacks serve a bare `swiftc` build, which has no Info.plist.
func plistString(_ key: String) -> String {
    (Bundle.main.object(forInfoDictionaryKey: key) as? String)?
        .trimmingCharacters(in: .whitespacesAndNewlines) ?? ""
}
let pluginID: String = { let v = plistString("JiraPluginID"); return v.isEmpty ? "jira-cli@jira-cli-marketplace" : v }()
let defaultSiteURL = plistString("JiraDefaultSiteURL")
let tokensPage = URL(string: "https://id.atlassian.com/manage-profile/security/api-tokens")!

/// The site URL as typed, without blanks or a trailing slash; nil unless it is an https URL with a host.
func normalizedSite(_ raw: String) -> String? {
    var s = raw.trimmingCharacters(in: .whitespacesAndNewlines)
    while s.hasSuffix("/") { s.removeLast() }
    guard let u = URL(string: s), u.scheme?.lowercased() == "https", let h = u.host(), !h.isEmpty else { return nil }
    return s
}

@main struct JiraSetup: App {
    @NSApplicationDelegateAdaptor(QuitOnClose.self) var delegate
    var body: some Scene {
        // Tall enough for the site, token, Tempo and plugin sections without scrolling;
        // resizable beyond that minimum.
        Window("Jira Setup", id: "setup") { Setup().frame(minWidth: 560, minHeight: 760) }
            .defaultSize(width: 560, height: 760)
            .windowResizability(.contentMinSize).windowStyle(.hiddenTitleBar)
    }
}

class QuitOnClose: NSObject, NSApplicationDelegate {
    func applicationShouldTerminateAfterLastWindowClosed(_: NSApplication) -> Bool { true }
}

/// The output of `jira check --json`.
struct Check: Decodable {
    struct Capability: Decodable, Hashable { let name, commands: String; let allowed: Bool }
    struct Route: Decodable { let type, url: String }
    struct Agile: Decodable { let allowed: Bool; let reason, error: String? }
    struct Tempo: Decodable { let configured, ok: Bool; let error: String? }
    let user, displayName, accountId, server: String
    let capabilities: [Capability]
    let tempoError: String?
    let route: Route
    let agile: Agile
    let tempo: Tempo
}

struct Setup: View {
    @State private var siteURL = defaultSiteURL
    @State private var email = ""
    @State private var token = ""
    @State private var tempoToken = ""
    @State private var check: Check?
    @State private var message: (ok: Bool, text: String)?
    @State private var busy = false

    var body: some View {
        Form {
            Section {
                HStack(spacing: 14) {
                    Image(systemName: "key.horizontal.fill")
                        .font(.system(size: 26, weight: .semibold)).foregroundStyle(.white)
                        .frame(width: 52, height: 52)
                        .background(.blue.gradient, in: .rect(cornerRadius: 12))
                    VStack(alignment: .leading, spacing: 2) {
                        Text("Jira Setup").font(.title2.bold())
                        Text("Connects the jira command to your Jira Cloud site")
                            .foregroundStyle(.secondary)
                    }
                }.padding(.vertical, 4)
            }
            Section {
                TextField("Jira site URL", text: $siteURL, prompt: Text("https://your-site.atlassian.net"))
                    .textContentType(.URL).autocorrectionDisabled().onSubmit(verify)
                TextField("Atlassian email", text: $email, prompt: Text("you@example.com"))
                    .textContentType(.emailAddress).onSubmit(verify)
                SecureField("Jira API token", text: $token, prompt: Text("Paste your token"))
                    .onSubmit(verify)
                HStack {
                    Link("Create a Jira API token", destination: tokensPage).font(.callout)
                    Spacer()
                }
                Text("A classic API token is recommended. Scoped tokens also work, but need the Jira Software read scopes for boards and sprints.")
                    .font(.caption).foregroundStyle(.secondary)
                SecureField("Tempo API token", text: $tempoToken, prompt: Text("Paste your Tempo token"))
                    .onSubmit(verify)
                HStack {
                    if let site = normalizedSite(siteURL),
                       let tempoPage = URL(string: site + "/plugins/servlet/ac/io.tempo.jira/tempo-app#!/configuration/api-integration") {
                        // Tempo -> Settings -> API Integration on the site (link not verified).
                        Link("Open Tempo API Integration", destination: tempoPage).font(.callout)
                    }
                    Spacer()
                    if busy { ProgressView().controlSize(.small) }
                    Button(token.isEmpty && tempoToken.isEmpty ? "Verify" : "Save & Verify", action: verify)
                        .buttonStyle(.borderedProminent).keyboardShortcut(.defaultAction).disabled(busy)
                }
            } footer: {
                if let m = message {
                    Label(m.text, systemImage: m.ok ? "checkmark.seal.fill" : "exclamationmark.triangle.fill")
                        .foregroundStyle(m.ok ? .green : .red).textSelection(.enabled)
                }
            }
            if let c = check {
                Section("Signed in") {
                    LabeledContent(c.displayName, value: c.accountId)
                    LabeledContent("Route", value: "\(c.route.type): \(c.route.url)")
                    LabeledContent("Boards and sprints", value: c.agile.allowed ? "yes" : "no (\(c.agile.reason ?? c.agile.error ?? "unavailable"))")
                    LabeledContent("Tempo", value: c.tempo.ok ? "ok" : (c.tempo.configured ? (c.tempo.error ?? "failed") : "not configured"))
                }
            }
            ClaudePlugin()
            if let c = check {
                capabilities("Jira", c.capabilities.filter { !$0.name.hasPrefix(tempo) })
                capabilities("Tempo", c.capabilities.filter { $0.name.hasPrefix(tempo) },
                             footer: c.tempoError ?? "Tempo also checks the period and account when you log time.")
            }
        }
        .formStyle(.grouped)
        .animation(.default, value: check?.user)
        .task { // show the saved token's status, if any, and the saved site
            if let c = try? await runCheck([]) {
                check = c
                if !c.server.isEmpty { siteURL = c.server }
            }
        }
    }

    let tempo = "Tempo: "

    func capabilities(_ title: String, _ caps: [Check.Capability], footer: String? = nil) -> some View {
        Section {
            ForEach(caps, id: \.self) { cap in
                let name = cap.name.replacingOccurrences(of: tempo, with: "")
                Label {
                    VStack(alignment: .leading, spacing: 2) {
                        Text(name.prefix(1).uppercased() + name.dropFirst())
                        Text(cap.commands).font(.caption.monospaced()).foregroundStyle(.secondary)
                    }
                } icon: {
                    Image(systemName: cap.allowed ? "checkmark.circle.fill" : "xmark.circle.fill")
                        .foregroundStyle(cap.allowed ? .green : .red)
                }
            }
        } header: {
            Text(title)
        } footer: {
            if let footer { Text(footer) }
        }
    }

    func verify() {
        let e = email.trimmingCharacters(in: .whitespacesAndNewlines)
        let t = token.trimmingCharacters(in: .whitespacesAndNewlines)
        let tt = tempoToken.trimmingCharacters(in: .whitespacesAndNewlines)
        busy = true
        Task {
            defer { busy = false }
            do {
                var saved: [String] = []
                // Check a new token before saving it, so a typo never replaces a working one.
                if !t.isEmpty {
                    guard let server = normalizedSite(siteURL) else {
                        throw Failure("Enter the Jira site URL, starting with https:// (for example https://your-site.atlassian.net).")
                    }
                    if e.isEmpty { throw Failure("Enter your Atlassian email with the Jira API token.") }
                    check = try await runCheck(["--url", server, "--email", e, "--token-stdin"], t)
                    let r = await run(jira, ["login", "--url", server, "--email", e, "--token-stdin"], t)
                    guard r.ok else { throw Failure(r.err) }
                    token = ""
                    saved.append("Jira token")
                }
                if !tt.isEmpty {
                    check = try await runCheck(["--tempo-token-stdin"], tt)
                    if let c = check, !c.tempo.ok { throw Failure(c.tempo.error ?? "The Tempo token was rejected.") }
                    let r = await run(jira, ["login", "--tempo-token-stdin"], tt)
                    guard r.ok else { throw Failure(r.err) }
                    tempoToken = ""
                    saved.append("Tempo token")
                }
                if saved.isEmpty {
                    check = try await runCheck([])
                    message = (true, "The saved login works.")
                } else {
                    check = try await runCheck([]) // show the saved state
                    message = (true, saved.joined(separator: " and ") + " saved in your Keychain.")
                }
            } catch {
                check = nil
                message = (false, "\(error)")
            }
        }
    }
}

struct Failure: Error, CustomStringConvertible {
    let description: String
    init(_ stderr: String) {
        description = stderr.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: "error: ", with: "")
    }
}

func runCheck(_ args: [String], _ input: String = "") async throws -> Check {
    let r = await run(jira, ["check", "--json"] + args, input)
    // `check` exits 1 when a configured item fails (Tempo rejected, no board access) but still
    // prints the full report; only a run without a report (bad login, no jira) is an error.
    if let c = try? JSONDecoder().decode(Check.self, from: Data(r.out.utf8)) { return c }
    guard r.ok else { throw Failure(r.err) }
    return try JSONDecoder().decode(Check.self, from: Data(r.out.utf8))
}

/// The Claude Code section: installs or updates the jira-cli plugin for this user.
/// Plugins are user settings in ~/.claude, shared by the claude CLI and the Code tab
/// of the Claude desktop app, so one install serves both.
struct ClaudePlugin: View {
    enum Status { case looking, noClaude, noPayload, ready(claude: String, installed: String?, stale: [String]) }
    @State private var state = Status.looking
    @State private var message: (ok: Bool, text: String)?
    @State private var busy = false
    let bundled = bundledPluginVersion()
    let skillCopy = NSHomeDirectory() + "/.claude/skills/jira-cli"

    var body: some View {
        Section {
            HStack {
                VStack(alignment: .leading, spacing: 2) {
                    Text("jira-cli plugin")
                    Text(status).font(.caption).foregroundStyle(.secondary)
                }
                Spacer()
                if busy { ProgressView().controlSize(.small) }
                if case let .ready(claude, installed, stale) = state, installed != bundled || !stale.isEmpty {
                    Button(installed == nil && stale.isEmpty ? "Install" : "Update") {
                        install(claude, update: installed != nil, stale: stale)
                    }
                        .disabled(busy)
                }
            }
        } header: {
            Text("Claude Code")
        } footer: {
            VStack(alignment: .leading, spacing: 4) {
                if let m = message {
                    Label(m.text, systemImage: m.ok ? "checkmark.seal.fill" : "exclamationmark.triangle.fill")
                        .foregroundStyle(m.ok ? .green : .red).textSelection(.enabled)
                }
                if case .ready = state, FileManager.default.fileExists(atPath: skillCopy) {
                    Text("\(skillCopy) also exists, so Claude would load the jira-cli skill twice. Remove that copy once the plugin is installed.")
                }
            }
        }
        .task { await refresh() }
    }

    var status: String {
        switch state {
        case .looking: "Looking for Claude Code…"
        case .noClaude: "Claude Code not found. Install it (or the Claude desktop app), then reopen Jira Setup."
        case .noPayload: "Not part of this installation: \(pluginMarketplaceDir) is missing."
        case let .ready(_, _, stale) where !stale.isEmpty:
            "Replaces the jira-cli plugin of an older installer (marketplace \(stale.joined(separator: ", "))) with \(bundled ?? "?")."
        case let .ready(_, installed?, _) where installed == bundled: "Installed (\(installed)). Teaches Claude the jira commands."
        case let .ready(_, installed?, _): "Version \(installed) installed, \(bundled ?? "?") available."
        case .ready: "Teaches Claude the jira commands, in the terminal and in the Claude app's Code tab."
        }
    }

    func refresh() async {
        guard bundled != nil else { state = .noPayload; return }
        guard let claude = await findClaude() else { state = .noClaude; return }
        let r = await run(claude, ["plugin", "list", "--json"], env: claudeEnv(claude))
        struct Installed: Decodable { let id: String; let version: String? }
        let list = (try? JSONDecoder().decode([Installed].self, from: Data(r.out.utf8))) ?? []
        state = .ready(claude: claude, installed: list.first { $0.id == pluginID }.map { $0.version ?? "?" },
                       stale: await staleMarketplaces(claude))
    }

    /// Marketplaces registered for this .pkg's directory under another name. An installer before
    /// 0.5.1 used another marketplace name for the same directory; `marketplace add` then reports
    /// the old name as ok and installing pluginID fails with not_found.
    func staleMarketplaces(_ claude: String) async -> [String] {
        let r = await run(claude, ["plugin", "marketplace", "list", "--json"], env: claudeEnv(claude))
        struct Marketplace: Decodable { let name: String; let path: String?; let installLocation: String? }
        let list = (try? JSONDecoder().decode([Marketplace].self, from: Data(r.out.utf8))) ?? []
        let current = pluginID.split(separator: "@", maxSplits: 1).last.map(String.init) ?? ""
        let dir = URL(fileURLWithPath: pluginMarketplaceDir).standardizedFileURL.path
        return list.filter { m in
            m.name != current && [m.path, m.installLocation].contains { p in
                p.map { URL(fileURLWithPath: $0).standardizedFileURL.path == dir } ?? false
            }
        }.map(\.name)
    }

    func install(_ claude: String, update: Bool, stale: [String]) {
        busy = true
        Task {
            defer { busy = false }
            do {
                // Removing a stale marketplace also uninstalls the plugin installed from it.
                for name in stale { try await step(claude, ["plugin", "marketplace", "remove", name, "--json"]) }
                // Both are idempotent: add reports a known marketplace as ok, update an up-to-date plugin.
                try await step(claude, ["plugin", "marketplace", "add", pluginMarketplaceDir, "--json"])
                try await step(claude, ["plugin", update && stale.isEmpty ? "update" : "install", pluginID, "--scope", "user", "--json"])
                message = (true, "Done. Start a new Claude Code session (in the terminal or the Claude app) to load it.")
            } catch {
                message = (false, "\(error)")
            }
            await refresh()
        }
    }

    /// Runs one `claude plugin ... --json` command; its last stdout line is {"outcome", "message"}.
    func step(_ claude: String, _ args: [String]) async throws {
        let r = await run(claude, args, env: claudeEnv(claude))
        struct Result: Decodable { let outcome: String; let message: String? }
        let last = r.out.split(separator: "\n").last.map(String.init) ?? ""
        let res = try? JSONDecoder().decode(Result.self, from: Data(last.utf8))
        guard r.ok, res?.outcome == "ok" else { throw Failure(res?.message ?? (r.err.isEmpty ? r.out : r.err)) }
    }
}

/// The plugin version shipped in this .pkg, from its marketplace manifest.
func bundledPluginVersion() -> String? {
    struct Manifest: Decodable { struct Plugin: Decodable { let name: String; let version: String? }; let plugins: [Plugin] }
    let url = URL(fileURLWithPath: pluginMarketplaceDir).appending(path: ".claude-plugin/marketplace.json")
    guard let data = try? Data(contentsOf: url), let m = try? JSONDecoder().decode(Manifest.self, from: data) else { return nil }
    return m.plugins.first { $0.name == "jira-cli" }?.version
}

/// The claude CLI: the usual install locations, then the copy bundled with the Claude
/// desktop app (newest version), then the interactive login shell's PATH (nvm and the
/// like). An app gets launchd's bare PATH, so `claude` alone wouldn't be found.
func findClaude() async -> String? {
    let fm = FileManager.default, home = NSHomeDirectory()
    let known = ["\(home)/.local/bin/claude", "\(home)/.claude/local/claude", "/opt/homebrew/bin/claude", "/usr/local/bin/claude"]
    if let c = known.first(where: { fm.isExecutableFile(atPath: $0) }) { return c }
    // ~/Library/Application Support/Claude/claude-code/<version>/<hash>/claude.app/Contents/MacOS/claude
    let root = "\(home)/Library/Application Support/Claude/claude-code"
    let versions = ((try? fm.contentsOfDirectory(atPath: root)) ?? [])
        .sorted { $0.compare($1, options: .numeric) == .orderedDescending }
    for v in versions {
        for h in (try? fm.contentsOfDirectory(atPath: "\(root)/\(v)")) ?? [] {
            let c = "\(root)/\(v)/\(h)/claude.app/Contents/MacOS/claude"
            if fm.isExecutableFile(atPath: c) { return c }
        }
    }
    return await shellLookup("claude")
}

/// `command -v NAME` in the user's interactive login shell. The answer goes through a
/// temp file, not a pipe: a background process started by the shell's rc files would
/// keep a pipe open, and reading it would never end. Gives up after 10 seconds.
func shellLookup(_ name: String) async -> String? {
    await Task.detached {
        let tmp = FileManager.default.temporaryDirectory.appending(path: "jira-setup-\(UUID().uuidString)")
        defer { try? FileManager.default.removeItem(at: tmp) }
        let p = Process()
        p.executableURL = URL(fileURLWithPath: ProcessInfo.processInfo.environment["SHELL"] ?? "/bin/zsh")
        p.arguments = ["-ilc", "command -v \"$0\" >\"$1\"", name, tmp.path(percentEncoded: false)]
        p.standardInput = FileHandle.nullDevice
        p.standardOutput = FileHandle.nullDevice
        p.standardError = FileHandle.nullDevice
        guard (try? p.run()) != nil else { return nil }
        let deadline = Date.now.addingTimeInterval(10)
        while p.isRunning && Date.now < deadline { try? await Task.sleep(for: .milliseconds(100)) }
        if p.isRunning { p.terminate(); return nil }
        let out = (try? String(contentsOf: tmp, encoding: .utf8)) ?? ""
        let c = out.trimmingCharacters(in: .whitespacesAndNewlines)
        return c.hasPrefix("/") && FileManager.default.isExecutableFile(atPath: c) ? c : nil
    }.value
}

/// claude's directory first on PATH: an npm install is a `#!/usr/bin/env node` script.
func claudeEnv(_ claude: String) -> [String: String] {
    var env = ProcessInfo.processInfo.environment
    let dir = URL(fileURLWithPath: claude).resolvingSymlinksInPath().deletingLastPathComponent().path(percentEncoded: false)
    env["PATH"] = [dir, "/opt/homebrew/bin", "/usr/local/bin", env["PATH"] ?? "/usr/bin:/bin:/usr/sbin:/sbin"].joined(separator: ":")
    return env
}

/// Runs a program off the main thread with input on stdin (the token never goes into argv).
func run(_ exe: String, _ args: [String], _ input: String = "", env: [String: String]? = nil)
    async -> (ok: Bool, out: String, err: String) {
    await Task.detached {
        let p = Process(), inp = Pipe(), out = Pipe(), err = Pipe()
        p.executableURL = URL(fileURLWithPath: exe)
        p.arguments = args
        if let env { p.environment = env }
        (p.standardInput, p.standardOutput, p.standardError) = (inp, out, err)
        do { try p.run() } catch { return (false, "", "Can't run \(exe): \(error.localizedDescription)") }
        inp.fileHandleForWriting.write(Data(input.utf8))
        try? inp.fileHandleForWriting.close()
        let o = out.fileHandleForReading.readDataToEndOfFile() // both outputs are small,
        let e = err.fileHandleForReading.readDataToEndOfFile() // so reading in turn can't block
        p.waitUntilExit()
        return (p.terminationStatus == 0, String(decoding: o, as: UTF8.self), String(decoding: e, as: UTF8.self))
    }.value
}
