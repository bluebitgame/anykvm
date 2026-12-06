#ifndef ANYKVM_TEST_AUDIO_PACER_PLATFORM_H
#define ANYKVM_TEST_AUDIO_PACER_PLATFORM_H

// Compile-time substitutes for Mach/POSIX services in the native worker test.
// No production code is replaced: the fixture includes audio_pacer_darwin.c.
#include <stdint.h>
#include <stddef.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>
#include <errno.h>

#define ssize_t ptrdiff_t
typedef unsigned int socklen_t;
typedef int pthread_t;
typedef int pthread_mutex_t;
typedef int pthread_cond_t;
typedef int *thread_policy_t;
typedef struct { uint32_t numer, denom; } mach_timebase_info_data_t;
struct thread_time_constraint_policy { uint32_t period, computation, constraint; int preemptible; };
#define QOS_CLASS_USER_INTERACTIVE 1
#define THREAD_TIME_CONSTRAINT_POLICY 1
#define THREAD_TIME_CONSTRAINT_POLICY_COUNT 4
#define TRUE 1
#define AF_INET 2
#define AF_INET6 30
struct sockaddr { uint8_t sa_len, sa_family; };
struct sockaddr_storage { uint8_t ss_len, ss_family; uint8_t padding[126]; };
struct sockaddr_in { uint8_t sin_len, sin_family; uint16_t sin_port; uint32_t sin_addr; };
struct sockaddr_in6 { uint8_t sin6_len, sin6_family; uint16_t sin6_port; uint32_t sin6_flowinfo; uint8_t sin6_addr[16]; uint32_t sin6_scope_id; };

#define sendto fixture_sendto
#define getsockname fixture_getsockname
#define dup fixture_dup
#define close fixture_close
ssize_t fixture_sendto(int, const void *, size_t, int, const struct sockaddr *, socklen_t);
int fixture_getsockname(int, struct sockaddr *, socklen_t *);
int fixture_dup(int);
int fixture_close(int);
int pthread_cond_wait(pthread_cond_t *, pthread_mutex_t *);
uint64_t mach_absolute_time(void);
int mach_wait_until(uint64_t);

#undef htons
static uint16_t htons(uint16_t v) { return (uint16_t)((v >> 8) | (v << 8)); }
static int pthread_mutex_init(pthread_mutex_t *m, const void *a) { (void)m; (void)a; return 0; }
static int pthread_mutex_lock(pthread_mutex_t *m) { (void)m; return 0; }
static int pthread_mutex_unlock(pthread_mutex_t *m) { (void)m; return 0; }
static int pthread_mutex_destroy(pthread_mutex_t *m) { (void)m; return 0; }
static int pthread_cond_init(pthread_cond_t *c, const void *a) { (void)c; (void)a; return 0; }
static int pthread_cond_broadcast(pthread_cond_t *c) { (void)c; return 0; }
static int pthread_cond_destroy(pthread_cond_t *c) { (void)c; return 0; }
static int pthread_create(pthread_t *t, const void *a, void *(*f)(void *), void *p) { (void)t; (void)a; (void)f; (void)p; return 0; }
static int pthread_join(pthread_t t, void **r) { (void)t; (void)r; return 0; }
static int pthread_set_qos_class_self_np(int q, int p) { (void)q; (void)p; return 0; }
static int pthread_self(void) { return 0; }
static int pthread_mach_thread_np(int t) { return t; }
static int thread_policy_set(int t, int p, thread_policy_t v, int n) { (void)t; (void)p; (void)v; (void)n; return 0; }
static int mach_timebase_info(mach_timebase_info_data_t *s) { s->numer = 1; s->denom = 1; return 0; }

#endif
