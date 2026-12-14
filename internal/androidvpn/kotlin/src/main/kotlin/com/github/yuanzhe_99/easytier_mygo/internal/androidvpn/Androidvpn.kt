package com.github.yuanzhe_99.easytier_mygo.internal.androidvpn

import android.Manifest
import android.app.Activity
import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.BroadcastReceiver
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.pm.PackageManager
import android.content.pm.ServiceInfo
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.net.VpnService
import android.net.wifi.WifiInfo
import android.net.wifi.WifiManager
import android.os.Build
import android.os.PowerManager
import android.provider.Settings
import android.system.OsConstants
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import android.util.Log
import dev.mygo.HostImpl
import dev.mygo.Native
import dev.mygo.NativeCloser
import dev.mygo.PluginHost
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.CountDownLatch
import java.util.concurrent.TimeUnit
import kotlin.coroutines.resume
import kotlinx.coroutines.suspendCancellableCoroutine

private const val TAG = "EasyTierMyGo"

/** Creates the VPN bridge for Go. */
fun makeVPN(): VPN = AndroidVPN

/** Events and the running service, shared by Go's bridge, the service and the tile. */
internal object VpnHub {
    private const val PREFS_NAME = "mygo_vpn_prefs"
    private const val PREF_SHOW_NOTIFICATION = "show_status_notification"

    val listeners = CopyOnWriteArrayList<(Event) -> kotlin.Unit>()
    @Volatile var service: MyGoVpnService? = null
    @Volatile var created = CountDownLatch(1)
    /** A start that came before Go watched (Always-on VPN at boot). */
    @Volatile var pendingStart: Event? = null
    @Volatile var status: String = ""
    /** Whether the service has an interface (its notification then says idle, not starting). */
    @Volatile var established = false
    /** Whether the persistent VPN status notification is enabled. */
    @Volatile var showNotification = true
    @Volatile private var prefLoaded = false

    fun loadNotificationPref(ctx: Context): Boolean {
        if (!prefLoaded) {
            val sp = ctx.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            showNotification = sp.getBoolean(PREF_SHOW_NOTIFICATION, true)
            prefLoaded = true
        }
        return showNotification
    }

    fun saveNotificationPref(ctx: Context, show: Boolean) {
        showNotification = show
        prefLoaded = true
        ctx.applicationContext.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            .edit()
            .putBoolean(PREF_SHOW_NOTIFICATION, show)
            .apply()
    }

    fun emit(e: Event) {
        if (e.kind == "start" && listeners.isEmpty()) pendingStart = e
        for (l in listeners) {
            try {
                l(e)
            } catch (t: Throwable) {
                Log.w(TAG, "event ${e.kind}: $t")
            }
        }
    }
}

/** Starts MyGoVpnService using foreground promotion only when needed. */
internal fun startVpnService(ctx: Context, intent: Intent, showNote: Boolean) {
    if (showNote) {
        intent.putExtra(MyGoVpnService.EXTRA_FOREGROUND, true)
        ctx.startForegroundService(intent)
        return
    }
    try {
        ctx.startService(intent)
    } catch (_: IllegalStateException) {
        // Background start restricted: satisfy Android's foreground-start contract
        // briefly and let onStartCommand drop the notification immediately.
        intent.putExtra(MyGoVpnService.EXTRA_FOREGROUND, true)
        ctx.startForegroundService(intent)
    }
}

private object AndroidVPN : VPN {
    private var netCallback: ConnectivityManager.NetworkCallback? = null
    private var screenReceiver: BroadcastReceiver? = null
    @Volatile private var lastWifiSSID: String = ""
    @Volatile private var lastNetSig: String = ""

    override suspend fun consent(): Boolean {
        val ctx = Native.context
        val intent = VpnService.prepare(ctx) ?: return true
        return suspendCancellableCoroutine { cont ->
            Native.onMain {
                try {
                    PluginHost.startForResult(intent) { code, _ ->
                        if (cont.isActive) cont.resume(code == Activity.RESULT_OK)
                    }
                } catch (t: Throwable) {
                    if (cont.isActive) cont.resume(false)
                }
            }
        }
    }

    override fun establish(cfg: Config): Long {
        val ctx = Native.context
        val showNote = VpnHub.loadNotificationPref(ctx)
        var svc = VpnHub.service
        if (svc == null) {
            VpnHub.created = CountDownLatch(1)
            val i = Intent(ctx, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_CONNECT)
            startVpnService(ctx, i, showNote)
            VpnHub.created.await(10, TimeUnit.SECONDS)
            svc = VpnHub.service ?: throw IllegalStateException("the VPN service did not start")
        }
        val b = svc.Builder().setSession(cfg.session).setMtu(cfg.mtu.toInt()).setBlocking(false)
        for (a in cfg.addresses) {
            val (ip, len) = split(a)
            runCatching { b.addAddress(ip, len) }.onFailure { Log.w(TAG, "addAddress $a: $it") }
        }
        for (r in cfg.routes) {
            val (ip, len) = split(r)
            runCatching { b.addRoute(ip, len) }.onFailure { Log.w(TAG, "addRoute $r: $it") }
        }
        for (d in cfg.dns) b.addDnsServer(d)
        for (s in cfg.search) b.addSearchDomain(s)
        if (cfg.allowed.isNotEmpty()) {
            for (p in cfg.allowed) {
                if (p != ctx.packageName) runCatching { b.addAllowedApplication(p) }
            }
        } else {
            b.addDisallowedApplication(ctx.packageName)
            for (p in cfg.disallowed) runCatching { b.addDisallowedApplication(p) }
        }
        // Without this Android blocks the family the VPN has no route of
        // (IPv6 while only EasyTier runs): it must reach the phone's own
        // connection instead.
        b.allowFamily(OsConstants.AF_INET)
        b.allowFamily(OsConstants.AF_INET6)
        if (Build.VERSION.SDK_INT >= 29) b.setMetered(false)
        // establish() needs this app to be the prepared VPN, which only
        // prepare() makes it: after a reboot, or when the daemon, the tile
        // or Always-on starts a network without the window asking first.
        // With consent given, prepare() returns null and takes the VPN.
        val pfd = b.establish()
            ?: (if (VpnService.prepare(ctx) == null) b.establish() else null)
            ?: throw IllegalStateException("Android has not allowed this app's VPN; open the app to allow it")
        VpnHub.status = cfg.status
        VpnHub.established = true
        Log.i(TAG, "vpn established: addrs=${cfg.addresses} routes=${cfg.routes.size} dns=${cfg.dns}")
        svc.notifyStatus()
        MyGoTileService.refresh(ctx)
        return pfd.detachFd().toLong()
    }

    override fun updateStatus(status: String) {
        if (VpnHub.status == status) return
        VpnHub.status = status
        VpnHub.service?.notifyStatus()
        MyGoTileService.refresh(Native.context)
    }

    override fun setStatusNotification(show: Boolean) {
        val ctx = Native.context
        VpnHub.saveNotificationPref(ctx, show)
        VpnHub.service?.applyNotificationPolicy()
    }

    override fun stop() {
        VpnHub.service?.shutdown()
    }

    override fun watch(onEvent: (Event) -> kotlin.Unit): AutoCloseable {
        VpnHub.listeners.add(onEvent)
        VpnHub.pendingStart?.let {
            VpnHub.pendingStart = null
            onEvent(it)
        }
        ensureNetworkCallback()
        ensureSystemWatchers()
        return NativeCloser {
            VpnHub.listeners.remove(onEvent)
            if (VpnHub.listeners.isEmpty()) stopWatchers()
        }
    }

    /** Reports changes of the phone's own connection (this app is outside its VPN, so its default network is the real one). */
    private fun ensureNetworkCallback() {
        if (netCallback != null) return
        val ctx = Native.context
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        val emitIfChanged = { reason: String ->
            val u = underlying()
            val sig = "${u.connected}|${u.wiFi}|${u.metered}|${u.ssid}|${u.dns.joinToString(",")}"
            if (sig != lastNetSig) {
                lastNetSig = sig
                VpnHub.emit(Event("network", reason))
            }
        }
        val makeCb = {
            if (Build.VERSION.SDK_INT >= 31) {
                object : ConnectivityManager.NetworkCallback(FLAG_INCLUDE_LOCATION_INFO) {
                    override fun onAvailable(network: Network) = emitIfChanged("available")
                    override fun onLost(network: Network) {
                        lastWifiSSID = ""
                        emitIfChanged("lost")
                    }
                    override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                        val wi = caps.transportInfo as? WifiInfo
                        if (wi != null) {
                            lastWifiSSID = cleanSSID(wi.ssid)
                        } else if (!caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI)) {
                            lastWifiSSID = ""
                        }
                        emitIfChanged("capabilities")
                    }
                }
            } else {
                object : ConnectivityManager.NetworkCallback() {
                    override fun onAvailable(network: Network) = emitIfChanged("available")
                    override fun onLost(network: Network) {
                        lastWifiSSID = ""
                        emitIfChanged("lost")
                    }
                    override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) =
                        emitIfChanged("capabilities")
                }
            }
        }
        val cb = makeCb()
        cm.registerDefaultNetworkCallback(cb)
        netCallback = cb
    }

    private fun ensureSystemWatchers() {
        if (screenReceiver != null) return
        val ctx = Native.context
        val recv = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                when (intent?.action) {
                    Intent.ACTION_SCREEN_ON -> VpnHub.emit(Event("screen", "on"))
                    Intent.ACTION_SCREEN_OFF -> VpnHub.emit(Event("screen", "off"))
                    PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED -> {
                        val pm = ctx.getSystemService(PowerManager::class.java)
                        val idle = pm?.isDeviceIdleMode == true
                        VpnHub.emit(Event("doze", if (idle) "on" else "off"))
                    }
                }
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_SCREEN_OFF)
            addAction(PowerManager.ACTION_DEVICE_IDLE_MODE_CHANGED)
        }
        if (Build.VERSION.SDK_INT >= 33) {
            ctx.registerReceiver(recv, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            ctx.registerReceiver(recv, filter)
        }
        screenReceiver = recv
    }

    private fun stopWatchers() {
        val ctx = Native.context
        netCallback?.let { cb ->
            runCatching { ctx.getSystemService(ConnectivityManager::class.java).unregisterNetworkCallback(cb) }
            netCallback = null
        }
        screenReceiver?.let { r ->
            runCatching { ctx.unregisterReceiver(r) }
            screenReceiver = null
        }
    }

    private fun cleanSSID(raw: String?): String {
        val s = (raw ?: "").trim('"')
        return if (s == "<unknown ssid>" || s == WifiManager.UNKNOWN_SSID) "" else s
    }

    override fun underlying(): Underlying {
        val ctx = Native.context
        val cm = ctx.getSystemService(ConnectivityManager::class.java)
        val net = cm.activeNetwork ?: return Underlying(false, false, false, "")
        val caps = cm.getNetworkCapabilities(net)
        val wifi = caps?.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) == true
        val metered = caps?.hasCapability(NetworkCapabilities.NET_CAPABILITY_NOT_METERED) != true
        val dns = cm.getLinkProperties(net)?.dnsServers?.mapNotNull { it.hostAddress } ?: emptyList()
        var ssid = ""
        if (wifi && ctx.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) == PackageManager.PERMISSION_GRANTED) {
            if (Build.VERSION.SDK_INT >= 29) {
                ssid = cleanSSID((caps?.transportInfo as? WifiInfo)?.ssid)
                if (ssid.isEmpty()) ssid = lastWifiSSID
            }
            if (ssid.isEmpty()) {
                @Suppress("DEPRECATION")
                ssid = cleanSSID(ctx.applicationContext.getSystemService(WifiManager::class.java)?.connectionInfo?.ssid)
            }
        }
        return Underlying(true, wifi, metered, ssid, dns)
    }

    override fun alwaysOn(): AlwaysOn {
        val svc = VpnHub.service ?: return AlwaysOn(false, false)
        return AlwaysOn(svc.isAlwaysOn, svc.isLockdownEnabled)
    }

    override fun openSettings() {
        Native.onMain {
            val a = Native.activity ?: return@onMain
            a.startActivity(Intent(Settings.ACTION_VPN_SETTINGS))
        }
    }

    override suspend fun askLocation(): Boolean = suspendCancellableCoroutine { cont ->
        Native.onMain {
            PluginHost.requestPermissions(arrayOf(Manifest.permission.ACCESS_FINE_LOCATION)) { ok ->
                if (cont.isActive) cont.resume(ok)
            }
        }
    }

    override fun locationAccess(): String {
        val ctx = Native.context
        if (ctx.checkSelfPermission(Manifest.permission.ACCESS_FINE_LOCATION) != PackageManager.PERMISSION_GRANTED) {
            return "none"
        }
        if (Build.VERSION.SDK_INT >= 29 &&
            ctx.checkSelfPermission(Manifest.permission.ACCESS_BACKGROUND_LOCATION) != PackageManager.PERMISSION_GRANTED) {
            return "foreground"
        }
        return "background"
    }

    override suspend fun askBackgroundLocation(): String {
        if (locationAccess() == "none") {
            val granted = askLocation()
            if (!granted || locationAccess() != "foreground") {
                return locationAccess()
            }
        }
        if (Build.VERSION.SDK_INT >= 29 && locationAccess() == "foreground") {
            suspendCancellableCoroutine<Boolean> { cont ->
                Native.onMain {
                    PluginHost.requestPermissions(arrayOf(Manifest.permission.ACCESS_BACKGROUND_LOCATION)) { ok ->
                        if (cont.isActive) cont.resume(ok)
                    }
                }
            }
        }
        return locationAccess()
    }

    override fun apps(): List<AppInfo> {
        val pm = Native.context.packageManager
        val main = Intent(Intent.ACTION_MAIN).addCategory(Intent.CATEGORY_LAUNCHER)
        return pm.queryIntentActivities(main, 0)
            .map { AppInfo(it.activityInfo.packageName, it.loadLabel(pm).toString()) }
            .filter { it.`package` != Native.context.packageName }
            .distinctBy { it.`package` }
            .sortedBy { it.label.lowercase() }
    }

    override fun deviceName(): String {
        val ctx = Native.context
        val name = runCatching { Settings.Global.getString(ctx.contentResolver, Settings.Global.DEVICE_NAME) }.getOrNull()
        return (name ?: Build.MODEL ?: "android").trim()
    }

    private fun split(s: String): Pair<String, Int> {
        val i = s.lastIndexOf('/')
        return if (i < 0) Pair(s, if (s.contains(':')) 128 else 32) else Pair(s.substring(0, i), s.substring(i + 1).toInt())
    }
}

/**
 * MyGoVpnService is the app's VPN: a foreground service whose interface the
 * daemon builds (VPN.establish). Always-on VPN and the Quick Settings tile
 * start it with no window; it then starts Go headless and tells it so.
 */
class MyGoVpnService : VpnService() {
    companion object {
        const val ACTION_CONNECT = "com.yuanzhe.easytiermygo.CONNECT"
        const val ACTION_STOP = "com.yuanzhe.easytiermygo.STOP"
        const val ACTION_START = "com.yuanzhe.easytiermygo.START"
        const val ACTION_RESTORE_NOTIFICATION = "com.yuanzhe.easytiermygo.RESTORE_NOTIFICATION"
        const val EXTRA_FOREGROUND = "foreground"
        private const val CHANNEL = "vpn"
        private const val NOTE = 1
    }

    private val mainHandler = android.os.Handler(android.os.Looper.getMainLooper())
    private var restoreReceiver: BroadcastReceiver? = null
    @Volatile private var shuttingDown = false
    @Volatile private var inForeground = false
    private var restoreWindowStart = 0L
    private var restoreCount = 0
    private val restoreRunnable = Runnable { restoreNotificationIfNeeded() }

    override fun onCreate() {
        super.onCreate()
        VpnHub.loadNotificationPref(this)
        VpnHub.service = this
        registerRestoreReceiver()
        VpnHub.created.countDown()
    }

    private fun registerRestoreReceiver() {
        if (restoreReceiver != null) return
        val recv = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                if (intent?.action != ACTION_RESTORE_NOTIFICATION) return
                if (shuttingDown || VpnHub.service !== this@MyGoVpnService || !VpnHub.showNotification) return
                mainHandler.removeCallbacks(restoreRunnable)
                mainHandler.postDelayed(restoreRunnable, 250L)
            }
        }
        val filter = IntentFilter(ACTION_RESTORE_NOTIFICATION)
        if (Build.VERSION.SDK_INT >= 33) {
            registerReceiver(recv, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(recv, filter)
        }
        restoreReceiver = recv
    }

    private fun restoreNotificationIfNeeded() {
        if (shuttingDown || VpnHub.service !== this || !VpnHub.showNotification) return
        val nm = getSystemService(NotificationManager::class.java)
        if (!nm.areNotificationsEnabled()) return
        val ch = nm.getNotificationChannel(CHANNEL)
        if (ch != null && ch.importance == NotificationManager.IMPORTANCE_NONE) return
        val now = android.os.SystemClock.elapsedRealtime()
        if (now - restoreWindowStart > 2000L) {
            restoreWindowStart = now
            restoreCount = 0
        }
        if (restoreCount >= 4) return
        restoreCount++
        foreground()
        nm.notify(NOTE, notification())
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        shuttingDown = false
        val showNote = VpnHub.loadNotificationPref(this)
        val startedAsForeground = intent?.getBooleanExtra(EXTRA_FOREGROUND, false) == true
        if (showNote) {
            foreground()
        } else {
            if (startedAsForeground) {
                foreground()
            }
            hideNotification()
        }
        when (intent?.action) {
            ACTION_CONNECT -> {}
            ACTION_STOP -> VpnHub.emit(Event("stop", "notification"))
            else -> {
                // Always-on VPN (action android.net.VpnService), a restart
                // after the process died (no intent) or the tile.
                HostImpl.startHeadless(applicationContext)
                val why = if (intent?.action == ACTION_START) "tile" else if (isAlwaysOn) "always-on" else "system"
                VpnHub.emit(Event("start", why))
            }
        }
        return START_STICKY
    }

    override fun onRevoke() {
        VpnHub.emit(Event("revoke", "revoked"))
        shutdown()
    }

    override fun onDestroy() {
        shuttingDown = true
        inForeground = false
        mainHandler.removeCallbacks(restoreRunnable)
        restoreReceiver?.let { r ->
            runCatching { unregisterReceiver(r) }
            restoreReceiver = null
        }
        if (VpnHub.service === this) VpnHub.service = null
        MyGoTileService.refresh(this)
        super.onDestroy()
    }

    /** Stops the foreground service; the interface goes away when Go closes its descriptor. */
    fun shutdown() {
        shuttingDown = true
        inForeground = false
        mainHandler.removeCallbacks(restoreRunnable)
        VpnHub.status = ""
        VpnHub.established = false
        stopForeground(STOP_FOREGROUND_REMOVE)
        getSystemService(NotificationManager::class.java).cancel(NOTE)
        stopSelf()
        MyGoTileService.refresh(this)
    }

    /** Applies the current status-notification visibility setting immediately. */
    fun applyNotificationPolicy() {
        mainHandler.post {
            if (shuttingDown || VpnHub.service !== this) return@post
            if (VpnHub.showNotification) {
                foreground()
                getSystemService(NotificationManager::class.java).notify(NOTE, notification())
            } else {
                hideNotification()
            }
        }
    }

    private fun hideNotification() {
        mainHandler.removeCallbacks(restoreRunnable)
        inForeground = false
        stopForeground(STOP_FOREGROUND_REMOVE)
        getSystemService(NotificationManager::class.java).cancel(NOTE)
    }

    private fun notification(): Notification {
        val nm = getSystemService(NotificationManager::class.java)
        if (nm.getNotificationChannel(CHANNEL) == null) {
            nm.createNotificationChannel(NotificationChannel(CHANNEL, "VPN", NotificationManager.IMPORTANCE_LOW))
        }
        val open = packageManager.getLaunchIntentForPackage(packageName)?.let {
            PendingIntent.getActivity(this, 0, it, PendingIntent.FLAG_IMMUTABLE)
        }
        val stop = PendingIntent.getService(this, 1, Intent(this, MyGoVpnService::class.java).setAction(ACTION_STOP),
            PendingIntent.FLAG_IMMUTABLE)
        val restore = PendingIntent.getBroadcast(
            this, 2, Intent(ACTION_RESTORE_NOTIFICATION).setPackage(packageName),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT
        )
        val b = Notification.Builder(this, CHANNEL)
            .setSmallIcon(R.drawable.ic_stat_mygo)
            .setContentTitle(getString(R.string.mygo_vpn_title))
            .setContentText(VpnHub.status.ifEmpty {
                getString(if (VpnHub.established) R.string.mygo_vpn_idle else R.string.mygo_vpn_starting)
            })
            .setOngoing(true)
            .setDeleteIntent(restore)
            .addAction(Notification.Action.Builder(null, getString(R.string.mygo_vpn_disconnect), stop).build())
        if (open != null) b.setContentIntent(open)
        return b.build()
    }

    private fun foreground() {
        val n = notification()
        try {
            if (Build.VERSION.SDK_INT >= 34) {
                startForeground(NOTE, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
            } else {
                startForeground(NOTE, n)
            }
            inForeground = true
        } catch (t: Throwable) {
            Log.w(TAG, "foreground: $t")
        }
    }

    /** Shows the connected networks in the notification when enabled. */
    fun notifyStatus() {
        mainHandler.post {
            if (shuttingDown || VpnHub.service !== this) return@post
            if (!VpnHub.showNotification) {
                hideNotification()
                return@post
            }
            if (!inForeground) {
                foreground()
            }
            getSystemService(NotificationManager::class.java).notify(NOTE, notification())
        }
    }
}

/** MyGoTileService is the Quick Settings tile: on while the VPN runs; a tap connects or disconnects. */
class MyGoTileService : TileService() {
    companion object {
        /** The tile while Quick Settings shows it. */
        @Volatile private var listening: MyGoTileService? = null

        /** Shows the VPN's current state on the tile: at once when it is on screen, else when it next is. */
        fun refresh(ctx: Context) {
            val l = listening
            if (l != null) {
                android.os.Handler(android.os.Looper.getMainLooper()).post { l.update() }
                return
            }
            runCatching { requestListeningState(ctx, ComponentName(ctx, MyGoTileService::class.java)) }
        }
    }

    override fun onStartListening() {
        listening = this
        update()
    }

    override fun onStopListening() {
        if (listening === this) listening = null
    }

    private fun update() {
        val t = qsTile ?: return
        val on = VpnHub.service != null && VpnHub.status.isNotEmpty()
        t.state = if (on) Tile.STATE_ACTIVE else Tile.STATE_INACTIVE
        if (Build.VERSION.SDK_INT >= 29) t.subtitle = VpnHub.status.ifEmpty { null }
        t.updateTile()
    }

    override fun onClick() {
        if (VpnHub.service != null && VpnHub.status.isNotEmpty()) {
            startService(Intent(this, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_STOP))
            return
        }
        if (VpnService.prepare(this) != null) {
            // Consent needs the app's window.
            val open = packageManager.getLaunchIntentForPackage(packageName) ?: return
            open.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
            if (Build.VERSION.SDK_INT >= 34) {
                startActivityAndCollapse(PendingIntent.getActivity(this, 0, open, PendingIntent.FLAG_IMMUTABLE))
            } else {
                @Suppress("DEPRECATION", "StartActivityAndCollapseDeprecated")
                startActivityAndCollapse(open)
            }
            return
        }
        startVpnService(
            this,
            Intent(this, MyGoVpnService::class.java).setAction(MyGoVpnService.ACTION_START),
            VpnHub.loadNotificationPref(this)
        )
    }
}
