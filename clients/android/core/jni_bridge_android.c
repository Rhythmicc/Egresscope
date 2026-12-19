#ifdef __ANDROID__
#include "jni_bridge.h"
#include <pthread.h>
#include <stdlib.h>

extern char* egresscope_start_daemon(char* dataDir, char* coreDir, int ipcPort);
extern void egresscope_stop_daemon(void);
extern char* egresscope_attach_vpn_fd(int masterFD);
extern char* egresscope_detach_vpn_fd(void);
extern void egresscope_free_string(char* ptr);

static JavaVM* g_jvm = NULL;
static pthread_mutex_t g_protect_mu = PTHREAD_MUTEX_INITIALIZER;
static jobject g_protector_obj = NULL;
static jmethodID g_protect_mid = NULL;

JNIEXPORT jint JNICALL JNI_OnLoad(JavaVM* vm, void* reserved) {
    (void)reserved;
    g_jvm = vm;
    return JNI_VERSION_1_6;
}

int egresscope_call_protect(int fd) {
    pthread_mutex_lock(&g_protect_mu);
    JavaVM* vm = g_jvm;
    jobject protector = g_protector_obj;
    jmethodID mid = g_protect_mid;
    if (vm == NULL || protector == NULL || mid == NULL) {
        pthread_mutex_unlock(&g_protect_mu);
        return 1;
    }

    JNIEnv* env = NULL;
    int attached = 0;
    jint env_res = (*vm)->GetEnv(vm, (void**)&env, JNI_VERSION_1_6);
    if (env_res == JNI_EDETACHED) {
        if ((*vm)->AttachCurrentThread(vm, &env, NULL) != JNI_OK) {
            pthread_mutex_unlock(&g_protect_mu);
            return 0;
        }
        attached = 1;
    } else if (env_res != JNI_OK || env == NULL) {
        pthread_mutex_unlock(&g_protect_mu);
        return 0;
    }

    jboolean ok = (*env)->CallBooleanMethod(env, protector, mid, (jint)fd);
    if ((*env)->ExceptionCheck(env)) {
        (*env)->ExceptionClear(env);
        ok = JNI_FALSE;
    }
    if (attached) {
        (*vm)->DetachCurrentThread(vm);
    }
    pthread_mutex_unlock(&g_protect_mu);
    return ok == JNI_TRUE ? 1 : 0;
}

JNIEXPORT void JNICALL
Java_com_egresscope_android_core_NativeBridge_nativeSetProtectCallback(
    JNIEnv* env, jclass clazz, jobject protector) {
    (void)clazz;
    pthread_mutex_lock(&g_protect_mu);
    if (g_protector_obj != NULL) {
        (*env)->DeleteGlobalRef(env, g_protector_obj);
        g_protector_obj = NULL;
        g_protect_mid = NULL;
    }
    if (protector != NULL) {
        jclass pcls = (*env)->GetObjectClass(env, protector);
        if (pcls != NULL) {
            jmethodID mid = (*env)->GetMethodID(env, pcls, "protect", "(I)Z");
            if (mid != NULL) {
                g_protector_obj = (*env)->NewGlobalRef(env, protector);
                g_protect_mid = mid;
            }
            (*env)->DeleteLocalRef(env, pcls);
        }
        if ((*env)->ExceptionCheck(env)) {
            (*env)->ExceptionClear(env);
        }
    }
    pthread_mutex_unlock(&g_protect_mu);
}

JNIEXPORT jstring JNICALL
Java_com_egresscope_android_core_NativeBridge_nativeStartDaemon(
    JNIEnv* env, jclass clazz, jstring jDataDir, jstring jCoreDir, jint ipcPort) {
    (void)clazz;
    const char* dataDir = jDataDir ? (*env)->GetStringUTFChars(env, jDataDir, NULL) : "";
    const char* coreDir = jCoreDir ? (*env)->GetStringUTFChars(env, jCoreDir, NULL) : "";

    char* resp = egresscope_start_daemon((char*)dataDir, (char*)coreDir, (int)ipcPort);
    if (jDataDir) (*env)->ReleaseStringUTFChars(env, jDataDir, dataDir);
    if (jCoreDir) (*env)->ReleaseStringUTFChars(env, jCoreDir, coreDir);

    jstring out = (*env)->NewStringUTF(env, resp ? resp : "{\"ok\":false,\"error\":\"null response\"}");
    egresscope_free_string(resp);
    return out;
}

JNIEXPORT void JNICALL
Java_com_egresscope_android_core_NativeBridge_nativeStopDaemon(JNIEnv* env, jclass clazz) {
    (void)env;
    (void)clazz;
    egresscope_stop_daemon();
}

JNIEXPORT jstring JNICALL
Java_com_egresscope_android_core_NativeBridge_nativeAttachVpnFd(
    JNIEnv* env, jclass clazz, jint masterFd) {
    (void)clazz;
    char* resp = egresscope_attach_vpn_fd((int)masterFd);
    jstring out = (*env)->NewStringUTF(env, resp ? resp : "{\"ok\":false,\"error\":\"null response\"}");
    egresscope_free_string(resp);
    return out;
}

JNIEXPORT jstring JNICALL
Java_com_egresscope_android_core_NativeBridge_nativeDetachVpnFd(JNIEnv* env, jclass clazz) {
    (void)clazz;
    char* resp = egresscope_detach_vpn_fd();
    jstring out = (*env)->NewStringUTF(env, resp ? resp : "{\"ok\":false,\"error\":\"null response\"}");
    egresscope_free_string(resp);
    return out;
}
#endif
