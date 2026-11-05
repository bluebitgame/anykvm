#ifndef ANYKVM_RFX_THREAD_H
#define ANYKVM_RFX_THREAD_H

#include <stdint.h>

#ifdef _WIN32
#ifndef _WIN32_WINNT
#define _WIN32_WINNT 0x0600
#endif
#include <stdlib.h>
#include <windows.h>

typedef HANDLE rfx_thread_t;
typedef CRITICAL_SECTION rfx_mutex_t;
typedef CONDITION_VARIABLE rfx_cond_t;
typedef struct {
  void *(*run)(void *);
  void *argument;
} rfx_thread_start;

static DWORD WINAPI rfx_thread_entry(LPVOID argument) {
  rfx_thread_start start = *(rfx_thread_start *)argument;
  free(argument);
  start.run(start.argument);
  return 0;
}
static int rfx_thread_create(rfx_thread_t *thread, const void *attributes,
                             void *(*run)(void *), void *argument) {
  (void)attributes;
  rfx_thread_start *start = malloc(sizeof(*start));
  if (!start)
    return -1;
  *start = (rfx_thread_start){run, argument};
  *thread = CreateThread(NULL, 0, rfx_thread_entry, start, 0, NULL);
  if (!*thread) {
    free(start);
    return -1;
  }
  return 0;
}
static void rfx_thread_join(rfx_thread_t thread, void **result) {
  (void)result;
  WaitForSingleObject(thread, INFINITE);
  CloseHandle(thread);
}
static void rfx_mutex_init(rfx_mutex_t *mutex, const void *attributes) {
  (void)attributes;
  InitializeCriticalSection(mutex);
}
static void rfx_mutex_destroy(rfx_mutex_t *mutex) {
  DeleteCriticalSection(mutex);
}
static void rfx_mutex_lock(rfx_mutex_t *mutex) { EnterCriticalSection(mutex); }
static void rfx_mutex_unlock(rfx_mutex_t *mutex) {
  LeaveCriticalSection(mutex);
}
static void rfx_cond_init(rfx_cond_t *condition, const void *attributes) {
  (void)attributes;
  InitializeConditionVariable(condition);
}
static void rfx_cond_destroy(rfx_cond_t *condition) { (void)condition; }
static void rfx_cond_wait(rfx_cond_t *condition, rfx_mutex_t *mutex) {
  SleepConditionVariableCS(condition, mutex, INFINITE);
}
static void rfx_cond_signal(rfx_cond_t *condition) {
  WakeConditionVariable(condition);
}
static void rfx_cond_broadcast(rfx_cond_t *condition) {
  WakeAllConditionVariable(condition);
}
static uint64_t rfx_now_ns(void) {
  LARGE_INTEGER ticks, frequency;
  QueryPerformanceCounter(&ticks);
  QueryPerformanceFrequency(&frequency);
  uint64_t value = (uint64_t)ticks.QuadPart,
           rate = (uint64_t)frequency.QuadPart;
  return value / rate * UINT64_C(1000000000) +
         value % rate * UINT64_C(1000000000) / rate;
}
static void rfx_thread_policy(int priority) {
  // Windows workers inherit the process priority; no real-time privilege is
  // required and capture/sending threads can continue to make progress.
  (void)priority;
}
#else
#include <pthread.h>
#include <time.h>
#ifdef __APPLE__
#include <mach/mach_time.h>
#include <pthread/qos.h>
#endif

typedef pthread_t rfx_thread_t;
typedef pthread_mutex_t rfx_mutex_t;
typedef pthread_cond_t rfx_cond_t;
#define rfx_thread_create pthread_create
#define rfx_thread_join pthread_join
#define rfx_mutex_init pthread_mutex_init
#define rfx_mutex_destroy pthread_mutex_destroy
#define rfx_mutex_lock pthread_mutex_lock
#define rfx_mutex_unlock pthread_mutex_unlock
#define rfx_cond_init pthread_cond_init
#define rfx_cond_destroy pthread_cond_destroy
#define rfx_cond_wait pthread_cond_wait
#define rfx_cond_signal pthread_cond_signal
#define rfx_cond_broadcast pthread_cond_broadcast

static uint64_t rfx_now_ns(void) {
#ifdef __APPLE__
  mach_timebase_info_data_t scale;
  mach_timebase_info(&scale);
  uint64_t ticks = mach_absolute_time();
  // Apple Silicon counters do not necessarily use nanosecond ticks.
  return ticks / scale.denom * scale.numer +
         ticks % scale.denom * scale.numer / scale.denom;
#else
  struct timespec time;
  clock_gettime(CLOCK_MONOTONIC, &time);
  return (uint64_t)time.tv_sec * UINT64_C(1000000000) + time.tv_nsec;
#endif
}
static void rfx_thread_policy(int priority) {
#ifdef __APPLE__
  if (priority) {
    struct sched_param parameters = {.sched_priority = priority};
    if (!pthread_setschedparam(pthread_self(), SCHED_RR, &parameters))
      return;
  }
  pthread_set_qos_class_self_np(QOS_CLASS_USER_INTERACTIVE, 0);
#else
  // Keep normal POSIX scheduling. Opening the codec must not require root or
  // a real-time scheduling capability on Linux and other Unix platforms.
  (void)priority;
#endif
}
#endif
#endif
