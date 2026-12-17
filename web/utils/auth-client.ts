import { createAuthClient } from 'better-auth/vue'

export const authClient = createAuthClient()

const ghubSignIn = async () => {
  const data = await authClient.signIn.social({
    provider: 'github'
  })
}

const { signIn, signOut, signUp, useSession, forgetPassword, resetPassword } = authClient

export { ghubSignIn, signIn, signOut, signUp, useSession, forgetPassword, resetPassword } 
