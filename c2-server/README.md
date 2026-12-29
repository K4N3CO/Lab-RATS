## Lab-RATS Tactical C2 Backend (`/c2-server`)

<img width="1156" height="671" alt="Screenshot 2026-12-29 at 4 26 48 AM" src="https://github.com/user-attachments/assets/09595d84-dbd3-4110-97f8-83fd809b04c8" />

### This directory contains the Node.js / Express backend server designed for deploying a relay C2 instance on **Render**, **Railway**, or **Fly.io** *(Option 2 in the main README)*.

## **Quick Deployment on** <a href="https://render.com" target="_blank">Render.com</a> 

1. Fork the **Lab-RATS-v1.6** repo.
2. Create a new **Web Service** on **Render** and **connect your Lab-RATS repository**.
3. Set the **Root Directory** to `c2-server`.
4. Set the **Build Command** to `npm install`.
5. Set the **Start Command** to `npm start`.
6. **Deploy!** Once live, copy your **Render URL** (e.g., `https://labrats-github1.onrender.com`).
7. Enter this URL into the **APK Builder** when prompted for the **C2 Webhook URL**.
