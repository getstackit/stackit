# Start on the populated branch tree so the first frame also works as a still.
Hide
Type@1ms "source ../chapters.sh; chapter 1 'Two branches. One stack.'"
Enter
Type@1ms "stackit tree"
Enter
Wait+Screen@8s /2 branches/
Show
Sleep 1800ms

Hide
Type@1ms "chapter 2 'Fix the API. Restack the UI.'"
Enter
Sleep 150ms
Show
Type@25ms "echo 'GET /cart/items' >> api.txt"
Enter
Type@38ms "stackit modify -a --into cart-api"
Enter
Wait+Screen@8s /Restacked cart-ui/
Sleep 2900ms

Hide
Type@1ms "chapter 3 'Preview both pull requests.'"
Enter
Sleep 150ms
Show
Type@40ms "stackit submit --stack --dry-run"
Enter
Wait+Screen@8s /Dry run complete/
Sleep 2600ms
