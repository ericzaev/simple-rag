<script setup lang="ts">
// Runs after auth.global, so the User is known: Admins land in administration, Members in chat.
definePageMeta({ middleware: () => navigateTo(useUser().value?.role === 'admin' ? '/apps' : '/chat') })
</script>

<template>
  <div />
</template>
