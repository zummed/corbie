const cart = Object.assign({}, input.cart)
for (const [item, n] of Object.entries(input.change)) cart[item] = (cart[item] || 0) + n
return cart
