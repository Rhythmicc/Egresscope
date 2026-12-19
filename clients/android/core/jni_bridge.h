#ifndef EGRESSCOPE_JNI_BRIDGE_H
#define EGRESSCOPE_JNI_BRIDGE_H

#ifdef __ANDROID__
#include <jni.h>
int egresscope_call_protect(int fd);
#endif

#endif
