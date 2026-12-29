const canvas = document.querySelector('canvas')
const pen = canvas.getContext('2d')
const colours = ['#006b45', '#ff8a1f', '#c8161d', '#0b62d6', '#17201b']
let colour = 0

function clear() {
  canvas.width = canvas.clientWidth * devicePixelRatio
  canvas.height = canvas.clientHeight * devicePixelRatio
  pen.scale(devicePixelRatio, devicePixelRatio)
  pen.lineWidth = 6
  pen.lineCap = 'round'
}

// Each line gets the next colour.
canvas.addEventListener('pointerdown', (e) => {
  pen.strokeStyle = colours[colour++ % colours.length]
  pen.beginPath()
  pen.moveTo(e.offsetX, e.offsetY)
  canvas.setPointerCapture(e.pointerId)
})
canvas.addEventListener('pointermove', (e) => {
  if (!e.buttons) return
  pen.lineTo(e.offsetX, e.offsetY)
  pen.stroke()
})
document.querySelector('button').addEventListener('click', clear)
clear()
