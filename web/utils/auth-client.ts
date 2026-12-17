import { createAuthClient } from 'better-auth/vue'

export const authClient = createAuthClient()

const ghubSignIn = async (callbackURL = '/home') => {
  await authClient.signIn.social({
    provider: 'github',
    callbackURL,
  })
}

const { signIn, signOut, signUp, useSession, forgetPassword, resetPassword } = authClient

export { ghubSignIn, signIn, signOut, signUp, useSession, forgetPassword, resetPassword } 
