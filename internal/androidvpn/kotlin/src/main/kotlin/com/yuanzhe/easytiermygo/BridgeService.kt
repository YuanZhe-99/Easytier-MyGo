package com.yuanzhe.easytiermygo

import android.app.Service
import android.content.Intent
import android.os.Binder
import android.os.IBinder
import android.os.Parcel
import android.os.ParcelFileDescriptor
import android.os.Parcelable
import android.system.Os
import android.system.OsConstants
import android.util.Log
import com.github.yuanzhe_99.easytier_mygo.internal.androidvpn.BridgeChannel
import com.github.yuanzhe_99.easytier_mygo.internal.androidvpn.BridgeHub
import dev.mygo.HostImpl
import java.io.FileDescriptor
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicBoolean

/**
 * Exported Bound Service (com.yuanzhe.easytiermygo.BridgeService) serving the
 * App Network Assistant (mygo-netbridge/v1) over authenticated AF_UNIX
 * Os.socketpair file descriptors (zero localhost TCP ports exposed).
 *
 * Binding with BIND_AUTO_CREATE boots headless Go via HostImpl.startHeadless
 * so sibling MyGo apps can wake the hub without opening the UI, and keeps the
 * hub exempt from Android 12-15 Cached-App Freezer while bound.
 */
class BridgeService : Service() {
    companion object {
        private const val TAG = "EasyTierMyGoBridge"
        const val ACTION_BRIDGE = "com.yuanzhe.easytiermygo.action.MYGO_NETBRIDGE"
        const val INTERFACE_DESCRIPTOR = "com.yuanzhe.easytiermygo.IMyGoNetBridge"
        const val TX_OPEN_SOCKETPAIR = IBinder.FIRST_CALL_TRANSACTION
    }

    private val consensusExecutor = Executors.newSingleThreadExecutor { r ->
        Thread(r, "mygo-id-consensus").apply { isDaemon = true }
    }
    private val consensusQueued = AtomicBoolean(false)

    private fun scheduleConsensusReconcile() {
        if (!consensusQueued.compareAndSet(false, true)) return
        val appCtx = applicationContext
        try {
            consensusExecutor.execute {
                try {
                    consensusQueued.set(false)
                    MyGoIdentityConsensus.resolve(appCtx)
                } catch (t: Throwable) {
                    Log.w(TAG, "background NodeID consensus failed: ${t.message}")
                }
            }
        } catch (_: Throwable) {
            consensusQueued.set(false)
        }
    }

    private val binder = object : Binder() {
        override fun onTransact(code: Int, data: Parcel, reply: Parcel?, flags: Int): Boolean {
            if (code != TX_OPEN_SOCKETPAIR) {
                return super.onTransact(code, data, reply, flags)
            }
            if (reply == null || (flags and IBinder.FLAG_ONEWAY) != 0) {
                return false
            }
            data.enforceInterface(INTERFACE_DESCRIPTOR)
            val callingUid = Binder.getCallingUid()
            val callerPkg = MyGoCertAllowlist.verifyCallingUid(this@BridgeService, callingUid)
                ?: throw SecurityException("BridgeService rejects unauthorized caller UID $callingUid")

            HostImpl.startHeadless(applicationContext)

            val fd0 = FileDescriptor()
            val fd1 = FileDescriptor()
            Os.socketpair(OsConstants.AF_UNIX, OsConstants.SOCK_STREAM, 0, fd0, fd1)

            var serverPfd: ParcelFileDescriptor? = null
            var clientPfd: ParcelFileDescriptor? = null
            var detachedServerFd = -1
            var handedOff = false
            try {
                try {
                    serverPfd = ParcelFileDescriptor.dup(fd0)
                    clientPfd = ParcelFileDescriptor.dup(fd1)
                } finally {
                    runCatching { Os.close(fd0) }
                    runCatching { Os.close(fd1) }
                }

                val sp = checkNotNull(serverPfd)
                val cp = checkNotNull(clientPfd)
                detachedServerFd = sp.detachFd()
                if (!BridgeHub.deliver(BridgeChannel(detachedServerFd.toLong(), callingUid.toLong(), callerPkg))) {
                    throw IllegalStateException("App Network Assistant queue full")
                }
                handedOff = true
                reply.writeNoException()
                reply.writeInt(1)
                cp.writeToParcel(reply, Parcelable.PARCELABLE_WRITE_RETURN_VALUE)
            } catch (t: Throwable) {
                if (!handedOff && detachedServerFd >= 0) {
                    runCatching { ParcelFileDescriptor.adoptFd(detachedServerFd).close() }
                }
                Log.w(TAG, "open socketpair failed for $callerPkg: ${t.message}")
                throw t
            } finally {
                if (detachedServerFd < 0) {
                    runCatching { serverPfd?.close() }
                }
                runCatching { clientPfd?.close() }
            }
            return true
        }
    }

    override fun onCreate() {
        super.onCreate()
        HostImpl.startHeadless(applicationContext)
        scheduleConsensusReconcile()
    }

    override fun onBind(intent: Intent?): IBinder {
        HostImpl.startHeadless(applicationContext)
        return binder
    }

    override fun onDestroy() {
        consensusExecutor.shutdown()
        super.onDestroy()
    }
}
