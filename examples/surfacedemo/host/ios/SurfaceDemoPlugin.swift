import UIKit

private final class SurfaceDemoView: UIView {
    typealias Start = @convention(c) (UInt) -> Int32
    typealias Tick = @convention(c) (Int32) -> Int32
    typealias Stop = @convention(c) () -> Void
    private let start: Start
    private let tick: Tick
    private let stop: Stop
    private let video = UIView()
    private let status = UILabel()
    private let controls = UIStackView()
    private var timer: Timer?
    private var running = false
    private var paused = false
    private var frames: UInt64 = 0
    private var observers: [NSObjectProtocol] = []

    init?(args: [String: Any]) {
        guard let a = args["start"] as? String, let ap = UInt(a), ap != 0,
              let b = args["tick"] as? String, let bp = UInt(b), bp != 0,
              let c = args["stop"] as? String, let cp = UInt(c), cp != 0 else { return nil }
        start = unsafeBitCast(ap, to: Start.self)
        tick = unsafeBitCast(bp, to: Tick.self)
        stop = unsafeBitCast(cp, to: Stop.self)
        super.init(frame: .zero)
        backgroundColor = .black
        addSubview(video)
        controls.axis = .vertical
        controls.spacing = 8
        controls.backgroundColor = UIColor.black.withAlphaComponent(0.7)
        status.numberOfLines = 0
        status.textColor = .white
        status.text = "Waiting for UIKit window…"
        controls.addArrangedSubview(status)
        for (title, action) in [("Pause / Resume", #selector(toggle)), ("Recreate surface", #selector(recreate))] {
            let button = UIButton(type: .system)
            button.setTitle(title, for: .normal)
            button.addTarget(self, action: action, for: .touchUpInside)
            controls.addArrangedSubview(button)
        }
        addSubview(controls)
        let center = NotificationCenter.default
        observers.append(center.addObserver(forName: UIApplication.willResignActiveNotification, object: nil, queue: .main) { [weak self] _ in self?.halt() })
        observers.append(center.addObserver(forName: UIApplication.didBecomeActiveNotification, object: nil, queue: .main) { [weak self] _ in self?.begin() })
    }
    required init?(coder: NSCoder) { fatalError("init(coder:) is unsupported") }
    override func layoutSubviews() {
        super.layoutSubviews()
        video.frame = bounds
        let top = safeAreaInsets.top + 12
        controls.frame = CGRect(x: 12, y: top, width: max(0, bounds.width - 24), height: 190)
    }
    override func didMoveToWindow() { super.didMoveToWindow(); if window == nil { halt() } else { begin() } }
    private func begin() {
        guard !running, window != nil, UIApplication.shared.applicationState == .active else { return }
        layoutIfNeeded()
        let handle = UInt(bitPattern: Unmanaged.passUnretained(video).toOpaque())
        guard start(handle) == 0 else { status.text = "Start failed: see Xcode console (Go log)"; return }
        running = true
        timer = Timer.scheduledTimer(withTimeInterval: 1.0 / 30, repeats: true) { [weak self] _ in self?.drawFrame() }
    }
    private func drawFrame() {
        let result = tick(paused ? 1 : 0)
        status.text = "iOS / IOSurface → Metal\nsubmitted \(frames) · \(paused ? "PAUSED" : "RUNNING")\nred TOP LEFT · blue BOTTOM RIGHT\nReference CPU upload at startup"
        frames += 1
        if result < 0 { status.text = "Render failed: see Xcode console (Go log)"; halt() }
    }
    private func halt() { timer?.invalidate(); timer = nil; if running { stop() }; running = false }
    @objc private func toggle() { paused.toggle() }
    @objc private func recreate() { halt(); begin() }
    deinit { timer?.invalidate(); for token in observers { NotificationCenter.default.removeObserver(token) } }
}

final class SurfaceDemoPlugin: MyGoPlugin {
    init() {
        PluginHost.registerView("gpusurface-demo") { _, args in
            if let view = SurfaceDemoView(args: args) { return view }
            let error = UILabel(); error.text = "Missing Go demo callbacks"; return error
        }
    }
    func call(_ method: String, _ args: [String: Any], _ reply: @escaping PluginReply) {
        reply(.failure(PluginFailure("Unsupported", "The view owns demo lifecycle")))
    }
}
