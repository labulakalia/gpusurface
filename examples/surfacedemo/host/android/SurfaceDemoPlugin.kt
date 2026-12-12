package dev.mygo

import android.content.Context
import android.graphics.Color
import android.view.Surface
import android.view.SurfaceHolder
import android.view.SurfaceView
import android.view.View
import android.widget.Button
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import org.json.JSONObject

// Go registers these through purego RegisterNatives before creating the view.
object SurfaceDemoNative {
    external fun start(surface: Surface): Int
    external fun tick(paused: Boolean): Int
    external fun stop()
}

private class SurfaceDemoView(context: Context) : FrameLayout(context), SurfaceHolder.Callback {
    private val video = SurfaceView(context)
    private val status = TextView(context)
    private var running = false
    private var paused = false
    private var frames = 0L
    private val draw = object : Runnable {
        override fun run() {
            if (!running) return
            val result = SurfaceDemoNative.tick(paused)
            status.text = "Android / AHardwareBuffer → EGL\n" +
                "submitted ${frames++} · ${if (paused) "PAUSED" else "RUNNING"}\n" +
                "red TOP LEFT · blue BOTTOM RIGHT\nReference CPU upload at startup"
            if (result < 0) {
                status.append("\nRender failed: see logcat (Go log)")
                halt()
            } else postDelayed(this, 33)
        }
    }
    init {
        setBackgroundColor(Color.BLACK)
        video.holder.addCallback(this)
        addView(video, LayoutParams(-1, -1))
        val panel = LinearLayout(context).apply {
            orientation = LinearLayout.VERTICAL
            setPadding(24, 24, 24, 24)
            setBackgroundColor(0xB0000000.toInt())
        }
        status.setTextColor(Color.WHITE)
        status.text = "Waiting for video Surface…"
        panel.addView(status)
        panel.addView(Button(context).apply {
            text = "Pause / Resume"
            setOnClickListener { paused = !paused }
        })
        panel.addView(Button(context).apply {
            text = "Recreate surface"
            setOnClickListener { halt(); begin() }
        })
        addView(panel, LayoutParams(-1, -2))
    }
    private fun begin() {
        if (running || windowVisibility != View.VISIBLE || !video.holder.surface.isValid) return
        val result = SurfaceDemoNative.start(video.holder.surface)
        if (result != 0) { status.text = "Start failed: see logcat (Go log)"; return }
        running = true
        post(draw)
    }
    private fun halt() {
        removeCallbacks(draw)
        if (running) SurfaceDemoNative.stop()
        running = false
    }
    override fun surfaceCreated(holder: SurfaceHolder) { begin() }
    override fun surfaceChanged(holder: SurfaceHolder, format: Int, width: Int, height: Int) { }
    override fun surfaceDestroyed(holder: SurfaceHolder) { halt() }
    override fun onWindowVisibilityChanged(visibility: Int) {
        super.onWindowVisibilityChanged(visibility)
        // Android can dispatch this during superclass initialization.
        if (visibility == View.VISIBLE) post { begin() } else if (running) halt()
    }
    override fun onDetachedFromWindow() { halt(); super.onDetachedFromWindow() }
}

class SurfaceDemoPlugin : MyGoPlugin {
    init { PluginHost.registerView("gpusurface-demo") { context, _, _ -> SurfaceDemoView(context) } }
    override fun call(method: String, args: JSONObject, reply: PluginReply) {
        reply.failure(PluginFailure("Unsupported", "The view owns demo lifecycle"))
    }
}
