<template>
    <h1 v-if="errText">
        Something went wrong...
        Sorry...
    </h1>

    <h1 v-else>
        Waiting for other player...
    </h1>

</template>

<script setup lang="ts">
import { useWindowFocus } from '@vueuse/core'
import type { APIChallenge, APIGetResponse } from '~/types/api'

/* This shit is trash and the polling is straight reused from home */

const router = useRouter()
const { data: sessionData } = await authClient.getSession()
const config = useRuntimeConfig()
const token = sessionData?.session.token
const { data: session } = await useSession(useFetch)
const route = useRoute()
const tableSide = route.params.side as string


const errText = ref()

const join = async () => {
    const res = await $fetch<APIGetResponse<string>>(`${config.public.apiBasedUrl}/v1/join/${tableSide.toUpperCase()}`, {
        headers: {
            Authorization: `Bearer ${token}`,
        },
        method: 'POST',
        onResponse: ({ response: _ }) => {
        },
        onResponseError: error => {
            console.error('Error accepting challenge:', error)
            errText.value = "Hmm, something went wrong"
        },
    })

    if (res.data != "") {
        router.push(`/game/${res.data}`)
    }
}
const focused = useWindowFocus()
let pollInterval: number | undefined

watch(focused, isFocused => (isFocused ? poll() : stopPoll()))
onMounted(() => poll())
onUnmounted(() => stopPoll())


const poll = () => {
    pollInterval = window.setInterval(() => {
        executeGetChallenges()
    }, 2000)
}

const stopPoll = () => {
    if (pollInterval) clearInterval(pollInterval)
}

const { data: challenges, execute: executeGetChallenges } = await useFetch<
    APIGetResponse<APIChallenge[]>
>(`${config.public.apiBasedUrl}/v1/user/${session.value?.user.id}/challenges`, {
    headers: { Authorization: `Bearer ${token}` },
    server: false,
})

const navigatedGameIds = new Set<string>()
watch(
    () => challenges.value?.data,
    data => {
        if (!data) return
        for (const c of data) {
            if (
                c.challenger === session.value?.user.id &&
                c.state === 'active' &&
                c.gameState !== 'awaiting_confirmation' &&
                c.gameId &&
                !navigatedGameIds.has(c.gameId)
            ) {
                navigatedGameIds.add(c.gameId)
                router.push(`/game/${c.gameId}`)
                return
            }
        }
    }
)

onMounted(async () => {
    await join()
})


</script>